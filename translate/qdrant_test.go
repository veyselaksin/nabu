package translate

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQdrantFailureInvalidatesEvaluation(t *testing.T) {
	for _, body := range []string{"unavailable", `{"result":[{"payload":{"translit":123}}]}`} {
		t.Run(body, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if body == "unavailable" {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				_, _ = w.Write([]byte(body))
			}))
			defer server.Close()
			vx, err := NewQdrantIndex(QdrantOptions{URL: server.URL}, VectorManifest{Model: "fake", Dims: 2, Docs: 1, Query: "test"})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := vx.SearchContext(context.Background(), []float32{1, 0}, 1, nil); err == nil {
				t.Fatal("backend failure became empty success")
			}
			llm := &fakeLLM{keywords: `{"keywords":["Brot"]}`, translation: `{"transliteration":"tꞽ"}`}
			tr := New(llm, fixtureIndex(t), Options{Vectors: vx, Embedder: &queryEmbedder{v: []float32{1, 0}}})
			_, err = Evaluate(context.Background(), tr, []SFTMeta{{ID: "s1", Split: "test", Lang: "English", Input: "bread", Reference: "tꞽ"}}, EvalOptions{})
			if err == nil || !strings.Contains(err.Error(), "retrieval fallback") || len(llm.calls) != 1 {
				t.Fatalf("database failure accepted by evaluation: %v; calls %d", err, len(llm.calls))
			}
			// Serving retains an explicitly reported BM25 fallback.
			res, err := tr.Translate(context.Background(), "bread")
			if err != nil || res.Retrieval != "bm25" || res.RetrievalNote == "" {
				t.Fatalf("serving fallback: %+v, %v", res, err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := vx.SearchContext(ctx, []float32{1, 0}, 1, nil); !errors.Is(err, context.Canceled) {
				t.Fatalf("lost cancellation: %v", err)
			}
		})
	}
}

func TestQdrantLoadRejectsEmptyCollection(t *testing.T) {
	manifest := VectorManifest{Model: "qwen3-embedding:fake", Dims: 2, Docs: 5, Built: time.Now()}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/collections/nabu_egy":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"config": map[string]any{"params": map[string]any{"vectors": map[string]any{"size": 2}}}}})
		case r.Method == http.MethodPost && r.URL.Path == "/collections/nabu_egy/points/scroll":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"points": []any{}, "next_page_offset": nil}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadQdrant(context.Background(), dir, QdrantOptions{URL: server.URL, Collection: "nabu_egy"}); err == nil {
		t.Fatal("LoadQdrant accepted an empty collection")
	}
}

func TestQdrantLoadAndSearch(t *testing.T) {
	doc := Doc{ID: "tla:1", Kind: KindSentence, Source: "tla", Stage: "earlier", Translit: "nfr", German: "gut"}
	manifest := VectorManifest{Model: "qwen3-embedding:fake", Dims: 2, Docs: 1, Built: time.Now(), Kinds: map[string]int{KindSentence: 1}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/collections/nabu_egy":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"config": map[string]any{"params": map[string]any{"vectors": map[string]any{"size": 2}}}}})
		case r.Method == http.MethodPost && r.URL.Path == "/collections/nabu_egy/points/scroll":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"points": []any{map[string]any{"payload": doc}}, "next_page_offset": nil}})
		case r.Method == http.MethodPost && r.URL.Path == "/collections/nabu_egy/points/search":
			_ = json.NewEncoder(w).Encode(map[string]any{"result": []any{map[string]any{"score": 0.9, "payload": doc}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	dir := t.TempDir()
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	vx, err := LoadQdrant(context.Background(), dir, QdrantOptions{URL: server.URL, Collection: "nabu_egy"})
	if err != nil {
		t.Fatal(err)
	}
	if vx.Len() != 1 || vx.Docs()[0].ID != doc.ID {
		t.Fatalf("loaded docs = %+v", vx.Docs())
	}
	hits := vx.Search([]float32{1, 0}, 1, func(d *Doc) bool { return d.Stage == "earlier" })
	if len(hits) != 1 || hits[0].ID != doc.ID || hits[0].Score != 0.9 {
		t.Fatalf("search hits = %+v", hits)
	}
	if got := vx.Search([]float32{1, 0}, 1, func(d *Doc) bool { return d.Stage == "late" }); len(got) != 0 {
		t.Fatalf("filtered search = %+v, want nil", got)
	}
}
