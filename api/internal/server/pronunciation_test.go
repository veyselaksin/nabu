package server

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/veyselaksin/nabu/g2p"
)

func TestHistoricalAvailability(t *testing.T) {
	historical, err := g2p.Historical("")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New([]*g2p.RuleSet{historical}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/g2p", strings.NewReader(`{"text":"nfr","ruleset":"egy-historical"}`)))
	if rec.Code != 503 || !strings.Contains(rec.Body.String(), "pronunciation_unavailable") {
		t.Fatal(rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/v1/rulesets", nil))
	var body struct {
		Rulesets []struct {
			Available bool `json:"available"`
		} `json:"rulesets"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Rulesets) != 1 || body.Rulesets[0].Available {
		t.Fatal(rec.Body.String())
	}
}

func TestSourcedReadingAPI(t *testing.T) {
	r, err := g2p.Load("../../../g2p/rules/egy-egyptological.yaml")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New([]*g2p.RuleSet{r}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/g2p", strings.NewReader(`{"text":"ꜥnḫ","ruleset":"egy-egyptological"}`)))
	var result g2p.PronunciationResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if rec.Code != 200 || !result.Complete || result.IPA != "ɑːnx" || len(result.Words) != 1 {
		t.Fatal(rec.Body.String())
	}
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/g2p", strings.NewReader(`{"text":"ꜥnḫ","ruleset":"egy-allen"}`)))
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "placeholder") {
		t.Fatal(rec.Body.String())
	}
}

func TestIncompleteHistoricalCannotSpeak(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lexicon.jsonl")
	if err := os.WriteFile(path, []byte(`{"lemma":"n","pronunciations":[{"ipa":"/na/","label":"Middle Egyptian, c. 1700 BCE","source":"wiktionary-egy","source_ref":"https://example.org/test"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := g2p.Historical(path)
	if err != nil {
		t.Fatal(err)
	}
	synth := &fakeSynth{}
	s, err := New([]*g2p.RuleSet{r}, Options{Synthesizer: synth})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "/v1/speak", strings.NewReader(`{"text":"n missing","ruleset":"egy-historical"}`)))
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "incomplete_pronunciation") || synth.lastIP != "" {
		t.Fatal(rec.Code, rec.Body.String(), synth.lastIP)
	}
}

func TestConvertBreadAndBeer(t *testing.T) {
	ruleset, err := g2p.Load("../../../g2p/rules/egy-egyptological.yaml")
	if err != nil {
		t.Fatal(err)
	}
	api, err := New([]*g2p.RuleSet{ruleset}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	recorder := httptest.NewRecorder()
	api.Handler().ServeHTTP(recorder, httptest.NewRequest("POST", "/v1/g2p",
		strings.NewReader(`{"text":"tʾ ḥnq.t","ruleset":"egy-egyptological"}`)))
	var result g2p.PronunciationResult
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if recorder.Code != 200 || !result.Complete || result.IPA != "tɑ ħɛnkɛt" || len(result.Words) != 2 {
		t.Fatalf("Convert failed: %d %s", recorder.Code, recorder.Body.String())
	}
	if result.Words[0].Form != "tʾ" || len(result.Words[0].Alternatives) != 1 ||
		result.Words[0].Alternatives[0].SourceRef != "https://edoc.hu-berlin.de/handle/18452/14302" {
		t.Fatalf("missing secondary-alif provenance: %+v", result.Words[0])
	}
}
