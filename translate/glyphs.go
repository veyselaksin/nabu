package translate

// Deterministic reading of Unicode hieroglyphs: words are looked up among
// the spellings the TLA corpus attests (hieroglyphs aligned word by word
// with transliteration), and single signs among the sign values of the
// Unicode Unikemet database. No language model is involved, so the same
// signs always give the same reading, and every word says where its
// reading comes from.

import (
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
	"golang.org/x/text/unicode/runenames"

	"github.com/veyselaksin/nabu/data/tla"
	"github.com/veyselaksin/nabu/data/unikemet"
)

// Methods of a GlyphWord.
const (
	// GlyphCorpus: the signs are a spelling attested in the corpus.
	GlyphCorpus = "corpus"
	// GlyphSignValue: a single sign not attested as a word, read with its
	// Unikemet sign value.
	GlyphSignValue = "sign"
	// GlyphClassifier: a classifier (determinative), which is not read aloud.
	GlyphClassifier = "classifier"
	// GlyphUnread: no reading is known for the sign.
	GlyphUnread = "unread"
)

// GlyphSign describes one hieroglyph.
type GlyphSign struct {
	Glyph string `json:"glyph"`
	// Code is the Gardiner-style sign code (e.g. "S34"), when known.
	Code        string `json:"code,omitempty"`
	Description string `json:"description,omitempty"`
	// Function and Value are Unikemet's kEH_Func and kEH_FVal.
	Function string `json:"function,omitempty"`
	Value    string `json:"value,omitempty"`
	// Seen is, for image readings, how the vision model described the sign
	// it reported under Code.
	Seen string `json:"seen,omitempty"`
	// Doubtful marks an image sign whose reported code and description
	// disagree: it is not read.
	Doubtful bool `json:"doubtful,omitempty"`
}

// GlyphAlternative is another reading the corpus attests for a spelling.
type GlyphAlternative struct {
	Form  string `json:"form"`
	Count int    `json:"count"`
}

// GlyphWord is one word of a reading.
type GlyphWord struct {
	Hieroglyphs string `json:"hieroglyphs"`
	// Form is the transliteration, "" when unread or a classifier.
	Form   string `json:"form,omitempty"`
	Method string `json:"method"`
	// Count is how often the corpus writes Form with these signs; Total how
	// often these signs occur as a word, with any reading.
	Count        int                `json:"count,omitempty"`
	Total        int                `json:"total,omitempty"`
	Alternatives []GlyphAlternative `json:"alternatives,omitempty"`
	LemmaID      string             `json:"lemma_id,omitempty"`
	Lemma        string             `json:"lemma,omitempty"`
	Gloss        string             `json:"gloss,omitempty"`
	Signs        []GlyphSign        `json:"signs"`
}

// GlyphAnalysis is the deterministic reading of a hieroglyphic text.
type GlyphAnalysis struct {
	Transliteration string      `json:"transliteration"`
	Words           []GlyphWord `json:"words"`
	// Read is how many words have a reading from the corpus or a sign value.
	Read int `json:"read"`
}

// Glosser returns the dictionary lemma and meaning of a corpus lemma, given
// its ID ("aed:…") and citation form. *Translator.LemmaGloss implements it.
type Glosser func(id, citation string) (lemma, gloss string, ok bool)

// GlyphReader reads Unicode hieroglyphs deterministically. It is safe for
// concurrent use once built.
type GlyphReader struct {
	spellings map[string]map[string]int // sign key → form → count
	maxSigns  int
	formLemma map[string]map[[2]string]int // form → {lemma ID, citation form} → count
	signs     map[rune]*unikemet.Record    // nil without Unikemet
	byCode    map[string]rune
	descWords map[rune]map[string]bool // core signs → words of their description
	descIDF   map[string]float64
	// Gloss, if set, adds dictionary meanings to words.
	Gloss Glosser
}

// ReadTLA reads and checksum-verifies the TLA corpus file.
func ReadTLA(path string) ([]tla.Sentence, error) {
	if err := verifyTLA(path); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return tla.Read(f)
}

// LoadUnikemet parses Unikemet.txt.
func LoadUnikemet(path string) (map[rune]*unikemet.Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	recs, _, err := unikemet.Parse(f)
	return recs, err
}

// NewGlyphReader indexes the word spellings of sentences. signs (may be nil)
// adds sign codes, descriptions and values from Unikemet; without it, sign
// codes come from the Unicode character names.
func NewGlyphReader(sentences []tla.Sentence, signs map[rune]*unikemet.Record) *GlyphReader {
	g := &GlyphReader{spellings: map[string]map[string]int{}, formLemma: map[string]map[[2]string]int{},
		signs: signs, byCode: map[string]rune{}}
	for _, s := range sentences {
		h := strings.Split(norm.NFC.String(s.Hieroglyphs), " ")
		t := strings.Split(s.Transliteration, " ")
		if len(h) != len(t) {
			continue
		}
		for i := range h {
			key, form := glyphKey(h[i]), tla.NormalizeForm(t[i])
			if key == "" || form == "" || strings.Contains(h[i], "<g>") {
				continue
			}
			if g.spellings[key] == nil {
				g.spellings[key] = map[string]int{}
			}
			g.spellings[key][form]++
			g.maxSigns = max(g.maxSigns, len([]rune(key)))
		}
		// The lemmatization gives each word's lemma as "id|citation form";
		// it is aligned with the transliteration word by word, so the
		// surface form (ḏi̯) finds its lemma (rḏi̯) by position.
		if lem := strings.Split(s.Lemmatization, " "); len(lem) == len(t) {
			for i, el := range lem {
				id, citation, ok := strings.Cut(el, "|")
				if f := tla.NormalizeForm(t[i]); ok && id != "" && f != "" {
					if g.formLemma[f] == nil {
						g.formLemma[f] = map[[2]string]int{}
					}
					g.formLemma[f][[2]string{id, citation}]++
				}
			}
		}
	}
	for r := rune(0x13000); r <= 0x1342F; r++ {
		if code, ok := strings.CutPrefix(runenames.Name(r), "EGYPTIAN HIEROGLYPH "); ok {
			if k := codeKey(code); k != "" {
				g.byCode[k] = r
			}
		}
	}
	for r, rec := range signs {
		if k := codeKey(rec.JSesh); k != "" {
			if _, taken := g.byCode[k]; !taken || rec.Core == "C" {
				g.byCode[k] = r
			}
		}
	}
	g.indexDescriptions()
	return g
}

// Spellings returns how many distinct word spellings are indexed.
func (g *GlyphReader) Spellings() int { return len(g.spellings) }

// HasSignData reports whether Unikemet sign data is loaded.
func (g *GlyphReader) HasSignData() bool { return g.signs != nil }

// SignByCode returns the hieroglyph for a Gardiner-style code ("S34",
// "s034", "Aa1").
func (g *GlyphReader) SignByCode(code string) (rune, bool) {
	r, ok := g.byCode[codeKey(code)]
	return r, ok
}

// Sign describes one hieroglyph.
func (g *GlyphReader) Sign(r rune) GlyphSign {
	s := GlyphSign{Glyph: string(r)}
	if rec := g.signs[r]; rec != nil {
		s.Code, s.Description, s.Function, s.Value = rec.JSesh, rec.Desc, rec.Func, rec.FVal
	}
	if s.Code == "" {
		if code, ok := strings.CutPrefix(runenames.Name(r), "EGYPTIAN HIEROGLYPH "); ok {
			s.Code = code
		}
	}
	return s
}

// ErrNoHieroglyphs is returned by Read for text without hieroglyphs.
var ErrNoHieroglyphs = errors.New("no Egyptian hieroglyphs in the text")

// Read reads Unicode hieroglyphs. Whitespace separates groups that are read
// independently; within a group, the signs are split into the attested
// spellings that cover the most signs with the fewest words, preferring
// frequent spellings.
func (g *GlyphReader) Read(text string) (*GlyphAnalysis, error) {
	a := &GlyphAnalysis{Words: []GlyphWord{}}
	for _, group := range strings.Fields(norm.NFC.String(text)) {
		key := glyphKey(group)
		if key == "" {
			continue
		}
		a.Words = append(a.Words, g.segment([]rune(key))...)
	}
	if len(a.Words) == 0 {
		return nil, ErrNoHieroglyphs
	}
	a.finish()
	return a, nil
}

// MarkDoubtful flags the signs in doubtful; a word made only of such signs
// is not read (shown as "?"), whatever the corpus or sign data say.
func (a *GlyphAnalysis) MarkDoubtful(doubtful map[rune]bool) {
	for i := range a.Words {
		w := &a.Words[i]
		all := len(w.Signs) > 0
		for j := range w.Signs {
			r := []rune(w.Signs[j].Glyph)[0]
			w.Signs[j].Doubtful = doubtful[r]
			all = all && doubtful[r]
		}
		if all {
			*w = GlyphWord{Hieroglyphs: w.Hieroglyphs, Method: GlyphUnread, Signs: w.Signs}
		}
	}
	a.finish()
}

// finish derives Transliteration and Read from the words.
func (a *GlyphAnalysis) finish() {
	a.Read = 0
	var forms []string
	for _, w := range a.Words {
		switch w.Method {
		case GlyphCorpus, GlyphSignValue:
			forms = append(forms, w.Form)
			a.Read++
		case GlyphUnread:
			forms = append(forms, "?")
		}
	}
	a.Transliteration = strings.Join(forms, " ")
}

func (g *GlyphReader) segment(signs []rune) []GlyphWord {
	const unknownCost = 3 // an unattested single sign costs more than a word
	type state struct {
		cost, freq, prev int
		ok               bool
	}
	n := len(signs)
	best := make([]state, n+1)
	best[0].ok = true
	for i := 0; i < n; i++ {
		if !best[i].ok {
			continue
		}
		for j := i + 1; j <= min(n, i+max(g.maxSigns, 1)); j++ {
			cost, freq := 0, 0
			if forms := g.spellings[string(signs[i:j])]; forms != nil {
				cost = 1
				for _, c := range forms {
					freq += c
				}
			} else if j == i+1 {
				cost = unknownCost
			} else {
				continue
			}
			c, f := best[i].cost+cost, best[i].freq+freq
			if b := best[j]; !b.ok || c < b.cost || (c == b.cost && f > b.freq) {
				best[j] = state{cost: c, freq: f, prev: i, ok: true}
			}
		}
	}
	var words []GlyphWord
	for j := n; j > 0; j = best[j].prev {
		words = append(words, g.word(signs[best[j].prev:j]))
	}
	for l, r := 0, len(words)-1; l < r; l, r = l+1, r-1 {
		words[l], words[r] = words[r], words[l]
	}
	return words
}

func (g *GlyphReader) word(signs []rune) GlyphWord {
	w := GlyphWord{Hieroglyphs: string(signs), Method: GlyphUnread}
	for _, r := range signs {
		w.Signs = append(w.Signs, g.Sign(r))
	}
	if forms := g.spellings[w.Hieroglyphs]; forms != nil {
		alts := make([]GlyphAlternative, 0, len(forms))
		for f, c := range forms {
			alts = append(alts, GlyphAlternative{Form: f, Count: c})
			w.Total += c
		}
		sort.Slice(alts, func(i, j int) bool {
			if alts[i].Count != alts[j].Count {
				return alts[i].Count > alts[j].Count
			}
			return alts[i].Form < alts[j].Form
		})
		w.Method, w.Form, w.Count = GlyphCorpus, alts[0].Form, alts[0].Count
		if len(alts) > 1 {
			w.Alternatives = alts[1:min(len(alts), 4)]
		}
		g.addGloss(&w)
		return w
	}
	// A single sign the corpus never writes as a word on its own.
	s := w.Signs[0]
	fn := strings.ToLower(s.Function)
	switch {
	case strings.HasPrefix(fn, "classifier") || strings.HasPrefix(fn, "determinative"):
		w.Method = GlyphClassifier
	case s.Value != "":
		// "ḏꞽ > dꞽ" lists an older value before a later one.
		parts := strings.Split(s.Value, ">")
		w.Method, w.Form = GlyphSignValue, strings.TrimSpace(parts[len(parts)-1])
		g.addGloss(&w)
	}
	return w
}

func (g *GlyphReader) addGloss(w *GlyphWord) {
	var best [2]string
	bestN := 0
	for lem, n := range g.formLemma[w.Form] {
		if n > bestN || (n == bestN && (lem[0] < best[0] || (lem[0] == best[0] && lem[1] < best[1]))) {
			best, bestN = lem, n
		}
	}
	if bestN == 0 {
		return
	}
	w.LemmaID = "aed:" + best[0]
	if g.Gloss != nil {
		if lemma, gloss, ok := g.Gloss(w.LemmaID, best[1]); ok {
			w.Lemma, w.Gloss = lemma, gloss
		}
	}
}

// glyphKey keeps only the hieroglyphs of s: variation selectors and the
// Egyptian format controls (quadrat layout) do not change which signs are
// written, and spellings differ in them.
func glyphKey(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 0x13000 && r <= 0x1342F) || (r >= 0x13460 && r <= 0x143FF) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// codeKey normalizes a sign code: "S034", "s34" → "S34"; "Aa1", "AA001" →
// "AA1"; "A14a" → "A14A".
func codeKey(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	i := strings.IndexFunc(code, unicode.IsDigit)
	if i <= 0 {
		return ""
	}
	j := i
	for j < len(code) && code[j] >= '0' && code[j] <= '9' {
		j++
	}
	n, err := strconv.Atoi(code[i:j])
	if err != nil {
		return ""
	}
	prefix, suffix := code[:i], code[j:]
	for _, r := range prefix + suffix {
		if r < 'A' || r > 'Z' {
			return ""
		}
	}
	return fmt.Sprintf("%s%d%s", prefix, n, suffix)
}

// descStop are words too general to identify a sign by.
var descStop = map[string]bool{"the": true, "and": true, "with": true, "for": true, "from": true,
	"its": true, "sign": true, "symbol": true, "hieroglyph": true, "hieroglyphic": true, "character": true,
	"representing": true, "represents": true, "representation": true, "depicting": true, "shape": true,
	"shaped": true, "image": true, "egyptian": true, "ancient": true, "one": true, "two": true, "which": true,
	"used": true, "like": true, "looks": true, "small": true, "large": true, "this": true, "that": true}

func descTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r < 'a' || r > 'z' }) {
		if len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss") {
			w = w[:len(w)-1]
		}
		if len(w) >= 3 && !descStop[w] {
			out[w] = true
		}
	}
	return out
}

func (g *GlyphReader) indexDescriptions() {
	g.descWords, g.descIDF = map[rune]map[string]bool{}, map[string]float64{}
	df := map[string]int{}
	for r, rec := range g.signs {
		// Core signs of the basic block with a sign-list code: composite
		// and extended signs cite basic ones ("ankh sign, S34") and would
		// compete with them.
		if rec.Core != "C" || rec.Desc == "" || rec.JSesh == "" || r < 0x13000 || r > 0x1342F {
			continue
		}
		toks := descTokens(rec.Desc + " " + rec.Func)
		g.descWords[r] = toks
		for w := range toks {
			df[w]++
		}
	}
	for w, n := range df {
		g.descIDF[w] = math.Log(float64(len(g.descWords)+1) / float64(n))
	}
}

// descScore is the IDF weight of the query words in the sign's description,
// normalized by the description's length so that the plain sign ("A thorn.")
// beats longer descriptions that also mention it.
func (g *GlyphReader) descScore(r rune, query map[string]bool) float64 {
	words := g.descWords[r]
	if len(words) == 0 {
		return 0
	}
	score := 0.0
	for w := range query {
		if words[w] {
			score += g.descIDF[w]
		}
	}
	return score / math.Sqrt(float64(len(words)))
}

// A description picks a sign when it scores at least minDescScore and
// descMargin times the runner-up (calibrated on Unikemet 18: "ankh" → S34
// 1.97 vs 1.14; "seated man" stays ambiguous at 1.61 vs 1.47).
const (
	minDescScore = 1.5
	descMargin   = 1.3
)

// ResolveSign turns a sign reported by a vision model, as a code and a
// description, into a hieroglyph. Small models name signs better than they
// recall sign-list codes, so with Unikemet descriptions loaded the code is
// kept only when the description does not clearly point to another sign.
// note explains any correction or doubt ("" when code and description
// agree); doubtful is set when they contradict each other and neither
// identifies the sign.
func (g *GlyphReader) ResolveSign(code, description string) (r rune, note string, doubtful, ok bool) {
	byCode, codeOK := g.SignByCode(code)
	query := descTokens(description)
	if len(g.descWords) == 0 || len(query) == 0 {
		return byCode, "", false, codeOK
	}
	var best rune
	bestScore, second := 0.0, 0.0
	for cand := range g.descWords {
		sc := g.descScore(cand, query)
		switch {
		case sc > bestScore || (sc == bestScore && sc > 0 && cand < best):
			if sc > bestScore {
				second = bestScore
			}
			best, bestScore = cand, sc
		case sc > second:
			second = sc
		}
	}
	codeScore := 0.0
	if codeOK {
		codeScore = g.descScore(byCode, query)
	}
	label := strings.TrimSpace(code)
	strong := bestScore >= minDescScore && bestScore >= descMargin*second
	switch {
	case codeOK && (!strong || codeScore >= bestScore/2):
		// Only a sign whose own description is known can contradict the
		// model's description.
		if codeScore == 0 && len(g.descWords[byCode]) > 0 {
			return byCode, fmt.Sprintf("described as %q, which does not match %s (%s)", description, label, strings.TrimRight(g.Sign(byCode).Description, ".")), true, true
		}
		return byCode, "", false, true
	case strong:
		s := g.Sign(best)
		if label == "" {
			return best, fmt.Sprintf("identified as %s (%s) from the description %q", s.Code, strings.TrimRight(s.Description, "."), description), false, true
		}
		return best, fmt.Sprintf("reported as %s but described as %q; read as %s (%s), which matches the description", label, description, s.Code, strings.TrimRight(s.Description, ".")), false, true
	}
	return 0, "", false, false
}
