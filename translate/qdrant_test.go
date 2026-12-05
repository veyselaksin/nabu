package translate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
