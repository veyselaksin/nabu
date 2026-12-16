package translate

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/veyselaksin/nabu/data/corpus"
)

func TestLemmaExamples(t *testing.T) {
	docs := []Doc{
		{ID: "repeated", Kind: KindSentence, Stage: "earlier", Translit: "nswt nswt nswt", German: "Herrscher", Lemmas: []string{"aed:1", "aed:1", "aed:1"}},
		{ID: "both", Kind: KindSentence, Stage: "earlier", Translit: "ꜥnḫ nswt", German: "Seine Majestät gedeiht", Lemmas: []string{"aed:1", "aed:2"}},
		{ID: "short", Kind: KindSentence, Translit: "nswt", German: "Herrscher", Lemmas: []string{"aed:1"}},
		{ID: "late", Kind: KindSentence, Stage: "late", Translit: "nswt", German: "Herrscher", Lemmas: []string{"aed:1", "aed:2"}},
		{ID: "held-out", Kind: KindSentence, TextID: "text-1", Stage: "earlier", Translit: "ꜥnḫ", German: "gedeihen", Lemmas: []string{"aed:1", "aed:2"}},
		{ID: "similar", Kind: KindSentence, Translit: "ḥnq.t", German: "Bier", Lemmas: []string{"aed:3"}},
		{ID: "entry", Kind: KindLexicon, Translit: "nswt", German: "Herrscher", Lemmas: []string{"aed:1"}},
		{ID: "untranslated", Kind: KindSentence, Translit: "nswt", Lemmas: []string{"aed:1"}},
		{ID: "too-long", Kind: KindSentence, Translit: strings.Repeat("nswt ", maxExampleWords+1), German: "Herrscher", Lemmas: []string{"aed:1"}},
	}
	translator := New(nil, fixtureIndex(t), Options{Vectors: &VectorIndex{docs: docs}})
	glossary := []Gloss{
		{ID: "aed:1", Match: MatchExact},
		{ID: "aed:1", Match: MatchExact},
		{ID: "aed:2", Match: MatchExact},
		{ID: "aed:3", Match: MatchSimilar},
		{ID: "coptic-dict:1", Match: MatchExact},
	}
	exclude := sameText(corpus.Sentence{TextID: "text-1", Translit: "held-out reference"})
	for _, limit := range []int{0, 1, 10} {
		hits := translator.lemmaExamples(glossary, exclude, limit)
		var got []string
		for _, hit := range hits {
			got = append(got, hit.ID)
		}
		want := []string{"both", "short", "repeated"}[:min(limit, 3)]
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("limit %d: got %v, want %v", limit, got, want)
		}
		if len(hits) > 0 && hits[0].Score != 2 {
			t.Errorf("duplicate lemma inflated score: %+v", hits[0])
		}
	}
	if got := translator.lemmaExamples([]Gloss{{ID: "aed:1", Match: MatchSimilar}}, nil, 10); len(got) != 0 {
		t.Errorf("similar gloss selected examples: %+v", got)
	}
}

func TestHybridLemmaExamples(t *testing.T) {
	vectors := &VectorIndex{
		Manifest: VectorManifest{Dims: 2},
		docs: []Doc{
			{ID: "distractor", Kind: KindSentence, Stage: "earlier", Translit: "ḥnq.t", German: "Bier"},
			{ID: "target", Kind: KindSentence, Stage: "earlier", Translit: "nswt", German: "Herrscher", Lemmas: []string{"aed:1"}},
			{ID: "aed:1", Kind: KindLexicon, Source: "aed", Translit: "nswt", English: "king"},
		},
		vecs: []float32{1, 0, 0.8, 0.6, 1, 0},
	}
	translator := New(nil, fixtureIndex(t), Options{Vectors: vectors, Examples: 1})
	query := []float32{1, 0}
	hits, glossary, err := translator.retrieveVector(context.Background(), query, "king", nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ID != "target" || len(glossary) == 0 || glossary[0].Match != MatchExact {
		t.Fatalf("lemma retrieval: hits %+v, glossary %+v", hits, glossary)
	}
	translator.opts.NoLemmaExamples = true
	hits, glossary, err = translator.retrieveVector(context.Background(), query, "king", nil, nil, nil)
	if err != nil || len(hits) != 1 || hits[0].ID != "distractor" || len(glossary) == 0 || glossary[0].Match != MatchExact {
		t.Fatalf("lemma ablation changed glossary or retained lemma ranking: %+v %+v %v", hits, glossary, err)
	}
	translator.opts.NoLemmaExamples = false
	translator.opts.NoExactGloss = true
	hits, _, _ = translator.retrieveVector(context.Background(), query, "king", nil, nil, nil)
	if len(hits) != 1 || hits[0].ID != "distractor" {
		t.Fatalf("vector-only retrieval: %+v", hits)
	}
	translator.opts.NoExactGloss = false
	hits, _, _ = translator.retrieveVector(context.Background(), query, "king", nil, nil, func(doc *Doc) bool { return doc.ID == "target" })
	if len(hits) != 1 || hits[0].ID != "distractor" {
		t.Fatalf("excluded sentence retrieved: %+v", hits)
	}
	hits, _, _ = translator.retrieveVector(context.Background(), query, "king", nil, nil, func(doc *Doc) bool { return doc.ID == "aed:1" })
	if len(hits) != 1 || hits[0].ID != "distractor" {
		t.Fatalf("excluded glossary entry selected examples: %+v", hits)
	}
}

func TestLemmaMetadataRebuild(t *testing.T) {
	docs := CorpusDocs([]corpus.Sentence{{ID: "tla:1", Source: "tla", Stage: "earlier", Translit: "nswt ꜥnḫ",
		German: "Der König möge leben", Lemmas: []string{"1", "", "2", "1"}}}, nil)
	want := []string{"aed:1", "aed:2", "aed:1"}
	if len(docs) != 1 || !reflect.DeepEqual(docs[0].Lemmas, want) {
		t.Fatalf("corpus lemma metadata: %+v", docs)
	}
	legacy := append([]Doc(nil), docs...)
	legacy[0].Lemmas = nil
	dir := t.TempDir()
	opts := BuildOptions{Model: "fake", Dims: 4}
	if err := BuildVectors(context.Background(), &fakeEmbedder{}, legacy, dir, opts); err != nil {
		t.Fatal(err)
	}
	embedder := &fakeEmbedder{}
	if err := BuildVectors(context.Background(), embedder, docs, dir, opts); err != nil {
		t.Fatal(err)
	}
	if embedder.calls != 0 {
		t.Fatalf("metadata-only rebuild made %d embedding calls", embedder.calls)
	}
	vectors, err := LoadVectors(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(vectors.Docs(), docs) {
		t.Errorf("metadata lost on rebuild: %+v", vectors.Docs())
	}
}
