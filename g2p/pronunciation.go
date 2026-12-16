package g2p

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const HistoricalID = "egy-historical"
const readingSource = "https://en.wiktionary.org/wiki/Appendix:Egyptian_pronunciation#Egyptological_pronunciation"
const secondaryAlifSource = "https://edoc.hu-berlin.de/handle/18452/14302"

type Alternative struct {
	IPA       string `json:"ipa"`
	Label     string `json:"label"`
	Source    string `json:"source"`
	SourceRef string `json:"source_ref"`
	License   string `json:"license"`
}
type PronouncedWord struct {
	Form         string        `json:"form"`
	Status       string        `json:"status"`
	Alternatives []Alternative `json:"alternatives"`
}
type PronunciationResult struct {
	IPA       string           `json:"ipa"`
	Ruleset   string           `json:"ruleset"`
	Reference string           `json:"reference"`
	Complete  bool             `json:"complete"`
	Words     []PronouncedWord `json:"words"`
}

// Historical reads the local merged lexicon, without embedding corpus data.
// Older records lacking entry provenance are deliberately not trusted for lookup.
func Historical(path string) (*RuleSet, error) {
	r := &RuleSet{ID: HistoricalID, Language: "egy", Name: "Middle Egyptian historical word readings (uncertain)", Version: "1.0.0", Reference: "Wiktionary: Middle Egyptian, c. 1700 BCE; reconstructed word readings, not connected-speech reconstruction"}
	if path == "" {
		return r, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r.lexicon = map[string][]Alternative{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 4<<20)
	for line := 1; sc.Scan(); line++ {
		var e struct {
			Lemma          string        `json:"lemma"`
			Pronunciations []Alternative `json:"pronunciations"`
		}
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("pronunciation lexicon line %d: %w", line, err)
		}
		for _, a := range e.Pronunciations {
			if a.Label != "Middle Egyptian, c. 1700 BCE" || a.IPA == "" || a.Source != "wiktionary-egy" || a.SourceRef == "" {
				continue
			}
			a.IPA = strings.Trim(a.IPA, "/[]")
			a.License = "CC-BY-SA-4.0"
			k := pronunciationKey(e.Lemma)
			duplicate := false
			for _, old := range r.lexicon[k] {
				if old == a {
					duplicate = true
				}
			}
			if !duplicate {
				r.lexicon[k] = append(r.lexicon[k], a)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(r.lexicon) == 0 {
		return nil, fmt.Errorf("no Middle Egyptian pronunciations with entry provenance; rebuild the corpus")
	}
	return r, nil
}
func (r *RuleSet) Available() bool { return r.ID != HistoricalID || len(r.lexicon) > 0 }

// Only equivalent yod/q spellings are normalized. Endings and boundaries remain.
func pronunciationKey(s string) string {
	return strings.NewReplacer("ꞽ", "j", "i̯", "j", "ḳ", "q").Replace(norm.NFC.String(s))
}

func (r *RuleSet) Convert(text string) (*PronunciationResult, error) {
	if r.ID == "egy-allen" {
		return nil, fmt.Errorf("egy-allen was an unsourced placeholder; use egy-egyptological or egy-historical")
	}
	if !utf8.ValidString(text) {
		return nil, &InvalidUTF8Error{Input: text}
	}
	if !r.Available() {
		return nil, fmt.Errorf("historical pronunciation unavailable: configure NABU_PRONUNCIATION_LEXICON with a rebuilt corpus lexicon.jsonl")
	}
	out := &PronunciationResult{Ruleset: r.ID, Reference: r.Reference, Complete: true, Words: []PronouncedWord{}}
	var phrase []string
	for _, form := range strings.Fields(norm.NFC.String(text)) {
		w := PronouncedWord{Form: form, Status: "unresolved", Alternatives: []Alternative{}}
		if r.ID == HistoricalID {
			w.Alternatives = append(w.Alternatives, r.lexicon[pronunciationKey(form)]...)
		} else {
			var ipa string
			var err error
			if r.reading == "egyptological" {
				ipa, err = r.readWord(form)
			} else {
				ipa, err = r.rawIPA(form)
			}
			if err != nil {
				return nil, err
			}
			ref := r.Reference
			if r.reading == "egyptological" {
				ref = readingSource
				if strings.ContainsRune(form, 'ʾ') {
					ref = secondaryAlifSource
				}
			}
			w.Alternatives = append(w.Alternatives, Alternative{IPA: ipa, Label: r.Name, Source: r.ID, SourceRef: ref, License: "Apache-2.0"})
		}
		unique := map[string]bool{}
		for _, a := range w.Alternatives {
			unique[a.IPA] = true
		}
		switch len(unique) {
		case 0:
			out.Complete = false
		case 1:
			if strings.ContainsAny(w.Alternatives[0].IPA, "V()~∅") {
				out.Complete = false
				break
			}
			w.Status = "resolved"
			phrase = append(phrase, w.Alternatives[0].IPA)
		default:
			w.Status = "ambiguous"
			out.Complete = false
		}
		out.Words = append(out.Words, w)
	}
	if out.Complete {
		out.IPA = strings.Join(phrase, " ")
	}
	if r.reading == "" && r.ID != HistoricalID {
		var err error
		out.IPA, err = r.rawIPA(text)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// readWord implements the Appendix's prose rules independently of its Lua code.
// Affix handling requires explicit boundaries; no morphology is guessed.
func (r *RuleSet) readWord(word string) (string, error) {
	if word == "ꜥnḫ" {
		return "ɑːnx", nil
	} // Appendix, exception paragraph.
	if strings.Contains(word, "=") {
		var parts []string
		for _, p := range strings.Split(word, "=") {
			if p == "" {
				continue
			}
			x, e := r.readWord(p)
			if e != nil {
				return "", e
			}
			parts = append(parts, x)
		}
		if len(parts) == 0 {
			return "", fmt.Errorf("empty suffix boundary")
		}
		return strings.Join(parts, " "), nil
	}
	if strings.HasPrefix(word, "s-") {
		x, e := r.readWord(strings.TrimPrefix(word, "s-"))
		return "s" + x, e
	}
	for _, suffix := range []string{".w", "-w"} {
		if strings.HasSuffix(word, suffix) {
			x, e := r.readWord(strings.TrimSuffix(word, suffix))
			return x + "uː", e
		}
	}
	// A period marks an attached ending. Keep its letters in the word; the
	// optional pre-suffix glottal stop of this convention is not used.
	word = strings.ReplaceAll(word, ".", "")
	if word == "" {
		return "", fmt.Errorf("empty word after boundaries")
	}
	// Explicit reduplication repeats a complete reading without epenthesis.
	if a, b, ok := strings.Cut(word, "-"); ok && a == b {
		x, e := r.readWord(a)
		return x + x, e
	}
	var sounds []string
	for i := 0; i < len(word); {
		c, _ := utf8.DecodeRuneInString(word[i:])
		rule := r.find(word, i, c)
		if rule == nil {
			return "", &UnknownGraphemeError{Input: word, Offset: utf8.RuneCountInString(word[:i]), Grapheme: cluster(word[i:])}
		}
		sounds = append(sounds, rule.ipa)
		i += len(rule.match)
	}
	vowel := func(s string) bool { return strings.ContainsAny(s, "ɑiuɛ") }
	if len(sounds) == 1 && !vowel(sounds[0]) {
		if strings.Contains("mnr", sounds[0]) {
			return "ɛ" + sounds[0], nil
		}
		return sounds[0] + "ɛ", nil
	}
	var out strings.Builder
	run := 0
	for i, s := range sounds {
		if !vowel(s) && i > 0 && !vowel(sounds[i-1]) && (i == 1 || i == len(sounds)-1 || run >= 2 || s == sounds[i-1]) {
			out.WriteString("ɛ")
			run = 0
		}
		out.WriteString(s)
		if vowel(s) {
			run = 0
		} else {
			run++
		}
	}
	return out.String(), nil
}

// Coverage measures entry coverage, not pronunciation accuracy. Only AED
// Egyptian entries are counted; Coptic records are excluded.
func (r *RuleSet) Coverage(path string) (map[string]int, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	counts := map[string]int{"entries": 0, "resolved": 0, "ambiguous": 0, "unresolved": 0, "errors": 0}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 4<<20)
	for sc.Scan() {
		var e struct {
			Source string `json:"source"`
			Lemma  string `json:"lemma"`
		}
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, err
		}
		if e.Source != "aed" {
			continue
		}
		counts["entries"]++
		result, err := r.Convert(e.Lemma)
		if err != nil {
			counts["errors"]++
			continue
		}
		status := "resolved"
		if !result.Complete {
			status = "unresolved"
			for _, w := range result.Words {
				if w.Status == "ambiguous" {
					status = "ambiguous"
					break
				}
			}
		}
		counts[status]++
	}
	return counts, sc.Err()
}
