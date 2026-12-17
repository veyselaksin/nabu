package translate

// Qdrant-backed vector storage. The client deliberately uses Qdrant's REST
// API instead of a generated SDK so the runtime has no database-specific Go
// dependency and can talk to a local Docker deployment or a hosted cluster.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
)

const defaultQdrantURL = "http://127.0.0.1:6333"

// QdrantOptions configures a Qdrant collection.
type QdrantOptions struct {
	URL        string
	Collection string
	APIKey     string
	HTTP       *http.Client
	Timeout    time.Duration
}

// QdrantIndex is a VectorStore backed by one Qdrant collection. Documents are
// stored as point payloads, so the database is the source of truth for both
// vectors and retrieval metadata.
type QdrantIndex struct {
	client     *qdrantClient
	collection string
	manifest   VectorManifest
	docs       []Doc
}

func NewQdrantIndex(opts QdrantOptions, manifest VectorManifest) (*QdrantIndex, error) {
	if strings.TrimSpace(opts.URL) == "" {
		opts.URL = defaultQdrantURL
	}
	if strings.TrimSpace(opts.Collection) == "" {
		opts.Collection = "nabu_egy"
	}
	if manifest.Model == "" {
		return nil, errors.New("qdrant: manifest must include model")
	}
	return &QdrantIndex{
		client: &qdrantClient{baseURL: strings.TrimRight(opts.URL, "/"), apiKey: opts.APIKey,
			http: opts.HTTP, timeout: opts.Timeout},
		collection: opts.Collection,
		manifest:   manifest,
	}, nil
}

func (q *QdrantIndex) Len() int                     { return len(q.docs) }
func (q *QdrantIndex) Docs() []Doc                  { return q.docs }
func (q *QdrantIndex) ManifestInfo() VectorManifest { return q.manifest }

// Search performs cosine search in Qdrant and applies the existing predicate
// locally. The overfetch keeps stage/kind/exclusion predicates useful without
// forcing callers to understand Qdrant's filter syntax.
func (q *QdrantIndex) Search(v []float32, k int, keep func(*Doc) bool) []ScoredDoc {
	hits, _ := q.SearchContext(context.Background(), v, k, keep)
	return hits
}

// SearchContext preserves backend errors so evaluation cannot mistake an
// unavailable database for successful retrieval with no matching documents.
func (q *QdrantIndex) SearchContext(ctx context.Context, v []float32, k int, keep func(*Doc) bool) ([]ScoredDoc, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if k <= 0 {
		return nil, nil
	}
	if len(v) < q.manifest.Dims || len(v) == 0 {
		return nil, errors.New("qdrant: embedding has too few dimensions")
	}
	limit := k * 20
	if limit < 100 {
		limit = 100
	}
	if limit > q.manifest.Docs {
		limit = q.manifest.Docs
	}
	var response qdrantSearchResponse
	err := q.client.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(q.collection)+"/points/search", map[string]any{
		"vector":       normalized(v[:q.manifest.Dims]),
		"limit":        limit,
		"with_payload": true,
		"with_vector":  false,
	}, &response)
	if err != nil {
		return nil, err
	}
	out := make([]ScoredDoc, 0, k)
	for _, p := range response.Result {
		var d Doc
		if err := decodePayload(p.Payload, &d); err != nil {
			return nil, err
		}
		if keep != nil && !keep(&d) {
			continue
		}
		out = append(out, ScoredDoc{Doc: d, Score: p.Score})
		if len(out) == k {
			break
		}
	}
	return out, nil
}

// LoadQdrant opens a collection and loads its payload documents. Loading
// payloads once keeps lemma indexing and vocabulary checks independent of
// database round trips; vectors remain in Qdrant and are never copied locally.
func LoadQdrant(ctx context.Context, dir string, opts QdrantOptions) (*QdrantIndex, error) {
	raw, err := os.ReadFile(path.Join(dir, "manifest.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("qdrant manifest missing in %s; run: make rag-index", dir)
		}
		return nil, err
	}
	var manifest VectorManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	q, err := NewQdrantIndex(opts, manifest)
	if err != nil {
		return nil, err
	}
	if err := q.client.collection(ctx, q.collection, manifest.Dims); err != nil {
		return nil, err
	}
	q.docs, err = q.scroll(ctx)
	if err != nil {
		return nil, err
	}
	// An empty or partial collection (e.g. Qdrant restarted on fresh storage)
	// would otherwise load fine and make every search fail, silently
	// degrading translation to keyword retrieval with no dictionary.
	if len(q.docs) == 0 || (manifest.Docs > 0 && len(q.docs) < manifest.Docs) {
		return nil, fmt.Errorf("qdrant collection %q holds %d documents but %s/manifest.json lists %d; "+
			"its storage was probably replaced: rebuild it with make rag-index", q.collection, len(q.docs), dir, manifest.Docs)
	}
	q.manifest.Docs = len(q.docs)
	return q, nil
}

// BuildQdrant embeds documents and upserts them into Qdrant. Existing points
// with the same deterministic IDs are updated, making rebuilds resumable at
// the database level. Set Reset to remove stale points before rebuilding.
type QdrantBuildOptions struct {
	QdrantOptions
	BuildOptions
	Reset bool
}

func BuildQdrant(ctx context.Context, emb Embedder, docs []Doc, dir string, opts QdrantBuildOptions) error {
	if len(docs) == 0 {
		return errors.New("qdrant: cannot build an empty collection")
	}
	if opts.Batch <= 0 {
		opts.Batch = 64
	}
	if opts.Model == "" {
		return errors.New("qdrant: embedding model is required")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	manifest := VectorManifest{Model: opts.Model, Dims: opts.Dims, CorpusBuilt: opts.CorpusBuilt,
		Built: time.Now().UTC().Truncate(time.Second), Query: QueryInstruction(opts.Model),
		QueryPrefix: QueryPrefix(opts.Model), Format: "qdrant cosine", License: "CC-BY-SA-4.0 (derived from the corpus sources; keep local, see DATA_LICENSES.md)"}
	if manifest.Dims <= 0 {
		// Qdrant needs dimensions before collection creation; infer it from the
		// first embedding below.
		manifest.Dims = 0
	}
	qURL := opts.URL
	if qURL == "" {
		qURL = defaultQdrantURL
	}
	client := &qdrantClient{baseURL: strings.TrimRight(qURL, "/"), apiKey: opts.APIKey,
		http: opts.HTTP, timeout: opts.Timeout}
	collection := opts.Collection
	if collection == "" {
		collection = "nabu_egy"
	}
	if opts.Reset {
		_ = client.do(ctx, http.MethodDelete, "/collections/"+url.PathEscape(collection), nil, nil)
	}
	for start := 0; start < len(docs); start += opts.Batch {
		end := start + opts.Batch
		if end > len(docs) {
			end = len(docs)
		}
		batch := docs[start:end]
		texts := make([]string, len(batch))
		for i, d := range batch {
			texts[i] = d.embedText()
		}
		vectors, err := embedRetry(ctx, emb, prefixDocuments(opts.Model, texts))
		if err != nil {
			return fmt.Errorf("embedding documents %d-%d: %w", start+1, end, err)
		}
		if manifest.Dims == 0 {
			manifest.Dims = len(vectors[0])
			if opts.Dims > 0 && opts.Dims < manifest.Dims {
				manifest.Dims = opts.Dims
			}
			if err := client.collection(ctx, collection, manifest.Dims); err != nil {
				return err
			}
		} else if start == 0 {
			if err := client.collection(ctx, collection, manifest.Dims); err != nil {
				return err
			}
		}
		points := make([]qdrantPoint, len(batch))
		for i, d := range batch {
			if len(vectors[i]) < manifest.Dims {
				return fmt.Errorf("embedding has %d dimensions, want %d", len(vectors[i]), manifest.Dims)
			}
			points[i] = qdrantPoint{ID: pointID(d.ID), Vector: normalized(vectors[i][:manifest.Dims]), Payload: d}
		}
		if err := client.upsert(ctx, collection, points); err != nil {
			return fmt.Errorf("upsert documents %d-%d: %w", start+1, end, err)
		}
		if opts.Progress != nil {
			fmt.Fprintf(opts.Progress, "\rindexed %d/%d", end, len(docs))
		}
	}
	if opts.Progress != nil {
		fmt.Fprintln(opts.Progress)
	}
	kinds := map[string]int{}
	for _, d := range docs {
		kinds[d.Kind]++
	}
	manifest.Docs, manifest.Kinds = len(docs), kinds
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	return os.WriteFile(path.Join(dir, "manifest.json"), append(raw, '\n'), 0o644)
}

func prefixDocuments(model string, texts []string) []string {
	prefix := documentPrefix(model)
	if prefix == "" {
		return texts
	}
	out := make([]string, len(texts))
	for i, text := range texts {
		out[i] = prefix + text
	}
	return out
}

func pointID(id string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	n := h.Sum64()
	if n == 0 {
		return 1
	}
	return n
}

type qdrantClient struct {
	baseURL, apiKey string
	http            *http.Client
	timeout         time.Duration
}
type qdrantPoint struct {
	ID      uint64    `json:"id"`
	Vector  []float32 `json:"vector"`
	Payload any       `json:"payload"`
}
type qdrantSearchPoint struct {
	Score   float64         `json:"score"`
	Payload json.RawMessage `json:"payload"`
}
type qdrantSearchResponse struct {
	Result []qdrantSearchPoint `json:"result"`
}
type qdrantScrollResponse struct {
	Result struct {
		Points []struct {
			Payload json.RawMessage `json:"payload"`
		} `json:"points"`
		Next json.RawMessage `json:"next_page_offset"`
	} `json:"result"`
}

func (c *qdrantClient) do(ctx context.Context, method, endpoint string, body any, out any) error {
	var r io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(raw)
	}
	if c.http == nil {
		c.http = &http.Client{}
	}
	if c.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+endpoint, r)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		req.Header.Set("api-key", c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("qdrant %s %s: %s: %s", method, endpoint, resp.Status, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}

func (c *qdrantClient) collection(ctx context.Context, name string, dims int) error {
	var info struct {
		Result struct {
			Config struct {
				Params struct {
					Vectors struct {
						Size int `json:"size"`
					} `json:"vectors"`
				} `json:"params"`
			} `json:"config"`
		} `json:"result"`
	}
	err := c.do(ctx, http.MethodGet, "/collections/"+url.PathEscape(name), nil, &info)
	if err == nil {
		if info.Result.Config.Params.Vectors.Size != dims {
			return fmt.Errorf("qdrant collection %q has dimension %d, want %d", name, info.Result.Config.Params.Vectors.Size, dims)
		}
		return nil
	}
	return c.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(name), map[string]any{"vectors": map[string]any{"size": dims, "distance": "Cosine"}}, nil)
}

func (c *qdrantClient) upsert(ctx context.Context, collection string, points []qdrantPoint) error {
	return c.do(ctx, http.MethodPut, "/collections/"+url.PathEscape(collection)+"/points?wait=true", map[string]any{"points": points}, nil)
}

func (q *QdrantIndex) scroll(ctx context.Context) ([]Doc, error) {
	var out []Doc
	var offset any
	for {
		body := map[string]any{"limit": 1000, "with_payload": true, "with_vector": false}
		if offset != nil {
			body["offset"] = offset
		}
		var resp qdrantScrollResponse
		if err := q.client.do(ctx, http.MethodPost, "/collections/"+url.PathEscape(q.collection)+"/points/scroll", body, &resp); err != nil {
			return nil, err
		}
		for _, p := range resp.Result.Points {
			var d Doc
			if err := decodePayload(p.Payload, &d); err != nil {
				return nil, err
			}
			out = append(out, d)
		}
		if len(resp.Result.Next) == 0 || string(resp.Result.Next) == "null" || len(resp.Result.Points) == 0 {
			break
		}
		offset = resp.Result.Next
	}
	return out, nil
}

func decodePayload(raw json.RawMessage, d *Doc) error {
	if len(raw) == 0 {
		return errors.New("missing payload")
	}
	return json.Unmarshal(raw, d)
}
