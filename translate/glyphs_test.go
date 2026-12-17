package translate

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/veyselaksin/nabu/data/tla"
	"github.com/veyselaksin/nabu/data/unikemet"
)

const (
	ankh = "𓋹" // S34
	loaf = "𓏙" // X8
	sedg = "𓇓" // M23
	tSgn = "𓏏" // X1
	thrn = "𓇮" // M44
	man  = "𓀀" // A1
)

func testGlyphReader() *GlyphReader {
	sentences := []tla.Sentence{
		{Hieroglyphs: ankh + " " + sedg + tSgn, Transliteration: "ꜥnḫ nswt", Lemmatization: "38530|ꜥnḫ 88040|nswt"},
		{Hieroglyphs: ankh + " " + loaf, Transliteration: "ꜥnḫ ḏi̯", Lemmatization: "38540|ꜥnḫ 851711|rḏi̯"},
		{Hieroglyphs: loaf + " " + ankh, Transliteration: "ḏi̯ ꜥnḫ", Lemmatization: "851711|rḏi̯ 38540|ꜥnḫ"},
		{Hieroglyphs: loaf, Transliteration: "ꞽmi̯", Lemmatization: "25120|ꞽmi̯"},
		{Hieroglyphs: "𓁹 <g>X</g>", Transliteration: "ꞽri̯ x", Lemmatization: ""}, // non-Unicode: skipped
		{Hieroglyphs: "a b c", Transliteration: "misaligned", Lemmatization: ""},
	}
	signs := map[rune]*unikemet.Record{
		[]rune(thrn)[0]: {JSesh: "M44", Func: "Phonemogram", FVal: "spd", Desc: "A thorn.", Core: "C"},
		[]rune(man)[0]:  {JSesh: "A1", Func: "Classifier (man)", Desc: "A seated man.", Core: "C"},
	}
	return NewGlyphReader(sentences, signs)
}

func TestGlyphReaderRead(t *testing.T) {
	g := testGlyphReader()
	for _, tc := range []struct{ in, want string }{
		{ankh + loaf, "ꜥnḫ ḏi̯"},       // unspaced: split into attested words
		{loaf + " " + ankh, "ḏi̯ ꜥnḫ"}, // ḏi̯ (2×) beats ꞽmi̯ (1×)
		{sedg + tSgn + "︀", "nswt"},    // variation selector ignored
		{thrn, "spd"},                  // single sign: Unikemet value
		{man + ankh, "ꜥnḫ"},            // classifier is not read
		{"𓃀", "?"},                     // nothing known
	} {
		a, err := g.Read(tc.in)
		if err != nil {
			t.Fatalf("Read(%q): %v", tc.in, err)
		}
		if a.Transliteration != tc.want {
			t.Errorf("Read(%q) = %q, want %q", tc.in, a.Transliteration, tc.want)
		}
	}
	a, _ := g.Read(loaf)
	if w := a.Words[0]; w.Method != GlyphCorpus || w.Count != 2 || w.Total != 3 || len(w.Alternatives) != 1 || w.Alternatives[0].Form != "ꞽmi̯" {
		t.Errorf("loaf word = %+v", w)
	}
	if _, err := g.Read("hello"); err != ErrNoHieroglyphs {
		t.Errorf("Read(latin) err = %v", err)
	}
}

func TestGlyphReaderGloss(t *testing.T) {
	g := testGlyphReader()
	g.Gloss = func(id, citation string) (string, string, bool) {
		switch {
		case id == "aed:88040":
			return "nswt", "king", true
		case citation == "rḏi̯":
			return "rḏi̯", "to give", true
		}
		return "", "", false
	}
	a, _ := g.Read(sedg + tSgn)
	if w := a.Words[0]; w.LemmaID != "aed:88040" || w.Gloss != "king" {
		t.Errorf("word = %+v", w)
	}
	// The lemma is found by position, not by its citation form (rḏi̯).
	a, _ = g.Read(loaf)
	if w := a.Words[0]; w.LemmaID != "aed:851711" || w.Gloss != "to give" {
		t.Errorf("ḏi̯ word = %+v", w)
	}
}

func TestSignByCode(t *testing.T) {
	g := testGlyphReader()
	for code, want := range map[string]string{"S34": ankh, "s034": ankh, "X8": loaf, "M44": thrn, "Aa1": "𓐍"} {
		r, ok := g.SignByCode(code)
		if !ok || string(r) != want {
			t.Errorf("SignByCode(%q) = %q, %v; want %q", code, string(r), ok, want)
		}
	}
	for _, code := range []string{"", "Z", "12", "S-3", "hwt"} {
		if _, ok := g.SignByCode(code); ok {
			t.Errorf("SignByCode(%q) succeeded", code)
		}
	}
	if s := g.Sign([]rune(ankh)[0]); s.Code != "S034" {
		t.Errorf("Sign(ankh) without Unikemet = %+v", s)
	}
}

func TestNotEnglish(t *testing.T) {
	for in, bad := range map[string]bool{
		"hwt-w": true, "ḥw-ỉ": true, "ḍi̯ to live": true, "nfr": true, "ꜥnḫ ḏi̯": true, "=f": true,
		"given life": false, "Life, given": false, "dj ankh (given life)": false, "": false, "Ptah": false,
	} {
		if got := notEnglish(in, "") != ""; got != bad {
			t.Errorf("notEnglish(%q) = %v, want %v", in, got, bad)
		}
	}
	if notEnglish("Nefer", "nfr") != "" {
		t.Error("a name with vowels was rejected")
	}
	if notEnglish("ankh", "ꜥnḫ") != "" {
		t.Error("ankh is a fine English rendering")
	}
	if notEnglish("hwt", "ḥw.t") == "" {
		t.Error("folded transliteration was accepted")
	}
}

// fakeModel answers sign identification and translation requests.
func fakeModel(t *testing.T, signs, english string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Content any `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		system, _ := req.Messages[0].Content.(string)
		reply := english
		if strings.HasPrefix(system, "You identify") {
			reply = signs
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": reply}}}})
	}))
}

func TestReadImageUsesCorpus(t *testing.T) {
	srv := fakeModel(t,
		`{"signs":[{"code":"S34","description":"ankh"},"X8: conical loaf}]}, {",{"code":"Q99Z","description":"?"}],"notes":""}`,
		`{"english":"hwt-w","notes":""}`)
	defer srv.Close()
	r := &HieroglyphReader{BaseURL: srv.URL, Model: "vision", Glyphs: testGlyphReader()}
	res, err := r.ReadImage(context.Background(), "image/png", []byte{1})
	if err != nil {
		t.Fatal(err)
	}
	if res.Transliteration != "ꜥnḫ ḏi̯" || res.Method != ReadingCorpus || res.Hieroglyphs != ankh+loaf {
		t.Errorf("reading = %+v", res)
	}
	if res.English != "" {
		t.Errorf("transliteration-like English kept: %q", res.English)
	}
	joined := strings.Join(res.Warnings, "\n")
	for _, want := range []string{"Q99Z", "looks like a transliteration", "vision model"} {
		if !strings.Contains(joined, want) {
			t.Errorf("warnings %q lack %q", joined, want)
		}
	}
	if res.Words[0].Signs[0].Seen != "ankh" {
		t.Errorf("seen description lost: %+v", res.Words[0].Signs[0])
	}
}

func TestReadTextIgnoresModelSigns(t *testing.T) {
	srv := fakeModel(t, ``, `{"english":"given life","notes":"formula"}`)
	defer srv.Close()
	r := &HieroglyphReader{BaseURL: srv.URL, Model: "vision", Glyphs: testGlyphReader()}
	res, err := r.ReadText(context.Background(), loaf+ankh)
	if err != nil {
		t.Fatal(err)
	}
	if res.Transliteration != "ḏi̯ ꜥnḫ" || res.English != "given life" || len(res.Warnings) != 0 {
		t.Errorf("reading = %+v", res)
	}
	if _, err := r.ReadText(context.Background(), "abc"); err == nil || !strings.Contains(err.Error(), "required") {
		t.Errorf("latin input err = %v", err)
	}
}

func TestResolveSign(t *testing.T) {
	g := testGlyphReader()
	g.signs[[]rune(ankh)[0]] = &unikemet.Record{JSesh: "S34", Func: "Logogram (life)", FVal: "ꜥnḫ", Desc: "A tie or strap, used with sandals (ankh sign).", Core: "C"}
	g.signs[[]rune(loaf)[0]] = &unikemet.Record{JSesh: "X8", Func: "Phonemogram", FVal: "ḏꞽ > dꞽ", Desc: "A conical loaf of bread, with a triangular finger mark at the bottom.", Core: "C"}
	for i := 0; i < 60; i++ { // filler signs so that words have realistic rarity
		g.signs[rune(0x13100+i)] = &unikemet.Record{JSesh: fmt.Sprintf("Z%d", 100+i), Desc: "A bird standing.", Core: "C"}
	}
	g.signs[[]rune(thrn)[0]].Desc = "A thorn."
	g.indexDescriptions()
	for _, tc := range []struct {
		code, desc, want string
		noted            bool
	}{
		{"S34", "ankh", ankh, false},                // agree
		{"A1", "Ankh", ankh, true},                  // wrong code, clear description
		{"H10", "Ankh, symbol of life", ankh, true}, // likewise
		{"", "conical loaf of bread", loaf, true},   // description only
		{"X8", "", loaf, false},                     // code only
		{"M44", "a thorn", thrn, false},
		{"M44", "something vague", thrn, true}, // kept, but flagged
	} {
		r, note, _, ok := g.ResolveSign(tc.code, tc.desc)
		if !ok || string(r) != tc.want || (note != "") != tc.noted {
			t.Errorf("ResolveSign(%q, %q) = %q, %q, %v; want %q (noted %v)", tc.code, tc.desc, string(r), note, ok, tc.want, tc.noted)
		}
	}
	if _, _, doubt, _ := g.ResolveSign("M44", "something vague"); !doubt {
		t.Error("a contradicting description did not make the sign doubtful")
	}
	if _, _, doubt, _ := g.ResolveSign("A1", "Ankh"); doubt {
		t.Error("a corrected sign was marked doubtful")
	}
	if _, _, _, ok := g.ResolveSign("Q99Z", "a bird standing"); ok {
		t.Error("an ambiguous description with a bad code resolved")
	}
}

func TestMarkDoubtful(t *testing.T) {
	g := testGlyphReader()
	a, _ := g.Read(ankh + " " + man + " " + loaf)
	if a.Transliteration != "ꜥnḫ ḏi̯" { // the classifier man is not read
		t.Fatalf("before = %q", a.Transliteration)
	}
	a.MarkDoubtful(map[rune]bool{[]rune(man)[0]: true, []rune(loaf)[0]: true})
	if a.Transliteration != "ꜥnḫ ? ?" || a.Read != 1 {
		t.Errorf("after = %q (read %d)", a.Transliteration, a.Read)
	}
	if w := a.Words[2]; w.Method != GlyphUnread || w.Form != "" || w.Count != 0 || !w.Signs[0].Doubtful {
		t.Errorf("doubtful word = %+v", w)
	}
}
