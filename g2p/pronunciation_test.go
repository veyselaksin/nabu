package g2p

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConventionalReading(t *testing.T) {
	r, e := Load("rules/egy-egyptological.yaml")
	if e != nil {
		t.Fatal(e)
	}
	for input, want := range map[string]string{"ꜥnḫ": "ɑːnx", "ḥtp": "ħɛtɛp", "h\u0323tp": "ħɛtɛp", "p.t": "pɛt", "=f": "fɛ", "ḥtp.w": "ħɛtɛpuː", "s-ḥtp": "sħɛtɛp", "sn-sn": "sɛnsɛn", "ꞽ": "i", "i̯": "i"} {
		got, err := r.ToIPA(input)
		if err != nil || got != want {
			t.Errorf("%q: %q, %v; want %q", input, got, err, want)
		}
	}
	for _, input := range []string{"nṯr.PL", "rmn.DU", "?", ".", "="} {
		if _, err := r.ToIPA(input); err == nil {
			t.Errorf("accepted unsupported %q", input)
		}
	}
}

func TestHistoricalEvidence(t *testing.T) {
	// Artificial lexical entries test lookup behavior, not linguistic claims.
	path := filepath.Join(t.TempDir(), "lexicon.jsonl")
	data := `{"lemma":"ꞽ","pronunciations":[{"label":"Middle Egyptian, c. 1700 BCE","ipa":"/i/","source":"wiktionary-egy","source_ref":"https://example.org/a"}]}
{"lemma":"n","pronunciations":[{"label":"Middle Egyptian, c. 1700 BCE","ipa":"/na/","source":"wiktionary-egy","source_ref":"https://example.org/b"},{"label":"Middle Egyptian, c. 1700 BCE","ipa":"/ni/","source":"wiktionary-egy","source_ref":"https://example.org/c"}]}
{"lemma":"m","pronunciations":[{"label":"Old Egyptian, c. 2500 BCE","ipa":"/ma/","source":"wiktionary-egy","source_ref":"https://example.org/d"}]}
{"lemma":"s","pronunciations":[{"label":"Middle Egyptian, c. 1700 BCE","ipa":"/sV/","source":"wiktionary-egy","source_ref":"https://example.org/e"}]}
{"lemma":"f","pronunciations":[{"label":"Middle Egyptian, c. 1700 BCE","ipa":"/fa/","source":"wiktionary-egy"}]}
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := Historical(path)
	if err != nil {
		t.Fatal(err)
	}
	for input, status := range map[string]string{"j": "resolved", "n": "ambiguous", "m": "unresolved", "j.w": "unresolved", "s": "unresolved", "f": "unresolved"} {
		out, err := r.Convert(input)
		if err != nil {
			t.Fatal(err)
		}
		if out.Words[0].Status != status {
			t.Errorf("%s: %+v", input, out)
		}
		if status != "resolved" && (out.Complete || out.IPA != "") {
			t.Errorf("unsafe combined IPA: %+v", out)
		}
	}
	out, _ := r.Convert("j missing")
	if out.Complete || out.IPA != "" || len(out.Words) != 2 {
		t.Fatal(out)
	}
	if _, err := r.ToIPA("j missing"); err == nil {
		t.Fatal("partial speech allowed")
	}
	missing, _ := Historical("")
	if _, err := missing.Convert("j"); err == nil || !strings.Contains(err.Error(), "unavailable") {
		t.Fatal(err)
	}
}
