package translate

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestChrF(t *testing.T) {
	var c ChrF
	c.Add("ꜥnḫ =f", "ꜥnḫ =f")
	if c.Score() != 100 {
		t.Errorf("identical = %v", c.Score())
	}
	var d ChrF
	d.Add("xyz", "abc")
	if d.Score() != 0 {
		t.Errorf("disjoint = %v", d.Score())
	}
	var e ChrF
	e.Add("", "abc")
	if e.Score() != 0 {
		t.Errorf("empty hypothesis = %v", e.Score())
	}
	// "ab" vs "abc": 1-grams P=1 R=2/3; 2-grams P=1 R=1/2; 3-grams: no hyp.
	var f ChrF
	f.Add("a b", "abc")
	p, r := 1.0, (2.0/3+0.5+0)/3
	want := 100 * 5 * p * r / (4*p + r)
	if math.Abs(f.Score()-want) > 1e-9 {
		t.Errorf("partial = %v, want %v", f.Score(), want)
	}
}

func TestEvaluateNoRetrieval(t *testing.T) {
	llm := &fakeLLM{translation: `{"transliteration": "tʾ ḥnq.t"}`}
	// Even with a failing embedding backend configured, the baseline must
	// neither query it nor generate German keywords.
	tr := New(llm, fixtureIndex(t), Options{NoRetrieval: true, Vectors: testVectors(t), Embedder: &queryEmbedder{err: errors.New("must not be called")}})
	metas := []SFTMeta{{ID: "s1", Split: "test", Lang: "English", Input: "bread and beer", Reference: "tʾ ḥnq.t", Group: "x:T1", MachineInput: true}}
	rep, err := Evaluate(context.Background(), tr, metas, EvalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(llm.calls) != 1 || llm.calls[0][1].Content != "English: bread and beer" {
		t.Fatalf("baseline made extra calls or supplied retrieved context: %+v", llm.calls)
	}
	if rep.Retrieval != "none" || rep.RetrievalCounts["none"] != 1 || rep.ChrF != 100 || rep.MachineInputs != 1 ||
		rep.LemmaExamples || rep.ExactGloss || rep.ExamplesPerPrompt != 0 || rep.GlossaryPerPrompt != 0 ||
		len(rep.Rows[0].Examples) != 0 || len(rep.Rows[0].Glossary) != 0 || rep.Rows[0].Group != "x:T1" || !rep.Rows[0].MachineInput {
		t.Fatalf("baseline report: %+v", rep)
	}
	if len(rep.DatasetSHA256) != 64 {
		t.Fatalf("missing dataset digest: %q", rep.DatasetSHA256)
	}
	// Hash only selected inputs: changing the backend or an unselected row
	// must not change it; changing a selected input must.
	tr.opts.NoRetrieval = false
	tr.opts.Vectors, tr.opts.Embedder = nil, nil
	llm.keywords = `{"keywords":["Brot"]}`
	metas = append(metas, SFTMeta{ID: "unused", Split: "test"})
	bm25, err := Evaluate(context.Background(), tr, metas, EvalOptions{Limit: 1})
	if err != nil || bm25.DatasetSHA256 != rep.DatasetSHA256 || bm25.RetrievalCounts["bm25"] != 1 {
		t.Fatalf("incomparable dataset digest: %+v, %v", bm25, err)
	}
	metas[0].Input = "beer and bread"
	changed, err := Evaluate(context.Background(), tr, metas, EvalOptions{Limit: 1})
	if err != nil || changed.DatasetSHA256 == rep.DatasetSHA256 {
		t.Fatalf("input change not reflected in digest: %+v, %v", changed, err)
	}
}

func TestEvaluateRejectsFallback(t *testing.T) {
	llm := &fakeLLM{keywords: `{"keywords":["Brot"]}`, translation: `{"transliteration":"tꞽ"}`}
	tr := New(llm, fixtureIndex(t), Options{Vectors: testVectors(t), Embedder: &queryEmbedder{err: errors.New("offline")}})
	metas := []SFTMeta{{ID: "s1", Split: "test", Lang: "English", Input: "bread", Reference: "tꞽ"}}
	_, err := Evaluate(context.Background(), tr, metas, EvalOptions{})
	if err == nil || !strings.Contains(err.Error(), "retrieval fallback") || len(llm.calls) != 1 {
		t.Fatalf("fallback must stop before generation: %v, calls %d", err, len(llm.calls))
	}
	if tr.opts.RequireRetrieval {
		t.Fatal("evaluation mutated the serving translator")
	}
	rep, err := Evaluate(context.Background(), tr, metas, EvalOptions{AllowFallback: true})
	if err != nil || rep.Fallbacks != 1 || rep.Retrieval != "hybrid" || rep.RetrievalCounts["bm25"] != 1 || !strings.Contains(rep.Rows[0].RetrievalNote, "offline") {
		t.Fatalf("fallback hidden from report: %+v, %v", rep, err)
	}
}

func TestEvaluate(t *testing.T) {
	llm := &fakeLLM{keywords: `{"keywords": ["Brot"]}`, translation: `{"transliteration": "tꞽ ḥnq.t"}`}
	tr := New(llm, fixtureIndex(t), Options{Examples: 2, Vectors: testVectors(t), Embedder: &queryEmbedder{v: []float32{1, 1, 0, 0}}})
	metas := []SFTMeta{
		{ID: "s1", Split: "test", Lang: "German", Input: "Brot und Bier", Reference: "tꞽ ḥnq.t", Group: "x:T1"},
		{ID: "s2", Split: "test", Lang: "English", Input: "bread", Reference: "tꞽ", Group: "t:tꞽ"},
		{ID: "s3", Split: "test", Lang: "German", Input: "König", Reference: "nswt", Group: "x:T2"},
	}
	rep, err := Evaluate(context.Background(), tr, metas, EvalOptions{Lang: "German", Label: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.N != 2 || rep.Retrieval != "hybrid" || rep.Exact != 0.5 || rep.Rows[0].ChrF != 100 || rep.Rows[1].ChrF > 20 {
		t.Errorf("report = %+v", rep)
	}
	// The reference itself is never among the examples given to the model.
	for _, call := range llm.calls {
		if len(call) > 1 && strings.HasSuffix(call[1].Content, "German: Brot und Bier") &&
			strings.Contains(call[1].Content, "→ tꞽ ḥnq.t\n") {
			t.Errorf("leak:\n%s", call[1].Content)
		}
	}
	if !strings.Contains(llm.calls[1][1].Content, "German: Brot und Bier") {
		t.Errorf("prompt: %s", llm.calls[1][1].Content)
	}
	if _, err := Evaluate(context.Background(), tr, metas, EvalOptions{Lang: "Coptic"}); err == nil {
		t.Error("no sentences: want error")
	}
}
