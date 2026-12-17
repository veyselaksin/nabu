// Package translate translates English into Egyptological transliteration
// with a language model, grounded by retrieval from the TLA corpus (RAG).
//
// The corpora translate their sentences into German, so a request runs in
// these steps:
//
//  1. the model turns the English text into German search terms, and the
//     BM25 Index retrieves TLA sentences whose German translation matches;
//  2. with a VectorIndex, the English text is also embedded and matched
//     against every corpus sentence and dictionary entry (cross-lingual),
//     and sentence rankings from BM25, vectors and matched lemma IDs are
//     fused (reciprocal-rank fusion);
//  3. the model translates the English text, with those sentences
//     (German translation → transliteration) as examples and the
//     dictionary entries as a glossary.
//
// Every output word is then looked up in the corpus. Confidence is the share
// of output words attested there: a vocabulary check, not a measure of
// grammatical or historical correctness.
package translate

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/veyselaksin/nabu/data/source"
	"github.com/veyselaksin/nabu/data/tla"
	"github.com/veyselaksin/nabu/script"
)

// Errors returned by Translate.
var (
	ErrEmptyInput  = errors.New("translate: nothing to translate")
	ErrInvalidUTF8 = errors.New("translate: text is not valid UTF-8")
	ErrModelOutput = errors.New("translate: the language model returned no usable transliteration")
	// ErrModelOverride is returned when a per-request model was requested but
	// the configured backend cannot switch models.
	ErrModelOverride = errors.New("translate: the configured backend cannot switch models")
	errNoTranslator  = errors.New("translate: nil Translator")
)

// Options configures a Translator.
type Options struct {
	// Examples is how many corpus sentences go into the prompt (default 8).
	Examples int
	// Model names the language model in results (default: the client's
	// Model, else "unknown").
	Model string
	// Vectors and Embedder enable vector retrieval; without them retrieval
	// is BM25 only.
	Vectors  VectorStore
	Embedder Embedder
	// Glossary is how many dictionary entries go into the prompt (default 10).
	Glossary int
	// Exclude, if set, drops matching documents from retrieval (evaluation
	// uses it to hide a test sentence's own text).
	Exclude func(*Doc) bool
	// NoExactGloss turns off the exact dictionary lookup (GlossIndex), so
	// that the glossary comes from vector search alone. For evaluation.
	NoExactGloss bool
	// NoRetrieval skips keyword generation, examples and glossary. The same
	// alphabet constraints and output checks still apply to this baseline.
	NoRetrieval bool
	// NoLemmaExamples disables only the lemma sentence ranking for ablations.
	NoLemmaExamples bool
	// RequireRetrieval rejects a configured hybrid backend's failure instead
	// of generating with a BM25 fallback. Evaluation enables this by default.
	RequireRetrieval bool
}

// Translator translates English into Middle Egyptian transliteration.
type Translator struct {
	llm       Chatter
	index     *Index
	gloss     *GlossIndex // nil without a vector index (it holds the lexicon)
	opts      Options
	lemmaDocs map[string][]int
}

// New returns a Translator using llm for generation and index for retrieval
// and the vocabulary check.
func New(llm Chatter, index *Index, opts Options) *Translator {
	if opts.Examples <= 0 {
		opts.Examples = 8
	}
	if opts.Glossary <= 0 {
		opts.Glossary = 10
	}
	if opts.Model == "" {
		if c, ok := llm.(*Client); ok && c.Model != "" {
			opts.Model = c.Model
		} else {
			opts.Model = "unknown"
		}
	}
	t := &Translator{llm: llm, index: index, opts: opts}
	if opts.Vectors != nil {
		t.lemmaDocs = indexLemmas(opts.Vectors.Docs())
		t.gloss = NewGlossIndex(opts.Vectors.Docs(), func(id string) int {
			aed, ok := strings.CutPrefix(id, "aed:")
			if !ok || index == nil {
				return 0
			}
			return index.LemmaCount(aed)
		})
	}
	return t
}

// LemmaGloss returns the dictionary lemma and meaning (English, else German)
// of a corpus lemma: by ID ("aed:38530"), else by its citation form
// ("rḏi̯"), since the corpus uses lemma IDs the dictionary lacks. It needs
// the vector index, which holds the dictionary; it implements Glosser.
func (t *Translator) LemmaGloss(id, citation string) (lemma, gloss string, ok bool) {
	if t == nil {
		return "", "", false
	}
	e, ok := t.gloss.Entry(id)
	if !ok && citation != "" {
		e, ok = t.gloss.ByLemma(citation)
	}
	if !ok {
		return "", "", false
	}
	if gloss = e.English; gloss == "" {
		gloss = e.German
	}
	return e.Translit, gloss, true
}

// Index returns the retrieval index.
func (t *Translator) Index() *Index { return t.index }

// Model returns the model name reported in results.
func (t *Translator) Model() string { return t.opts.Model }

// Word is one output word and its attestation in the corpus.
type Word struct {
	Form     string `json:"form"`
	Attested bool   `json:"attested"`
	// Count is how often the form occurs in the corpus.
	Count int `json:"count"`
	// Foreign lists graphemes that the corpus never writes (e.g. a bare
	// "i" where the TLA writes "ꞽ" or "i̯"). The G2P and script stages
	// reject such words.
	Foreign []string `json:"foreign,omitempty"`
	// Lemma and Gloss are the dictionary entry the corpus most often
	// analyses this form as, and its meaning: what the word says, whatever
	// the model intended. Empty when the form is not in the lemmatized corpus.
	LemmaID string `json:"lemma_id,omitempty"`
	Lemma   string `json:"lemma,omitempty"`
	Gloss   string `json:"gloss,omitempty"`
	// Evidence is the strongest support found for the word: "dictionary"
	// (its lemma is a dictionary entry matched to a word of the input),
	// "example" (it occurs in a retrieved example sentence), "corpus" (it
	// occurs somewhere in the corpus) or "none".
	Evidence string `json:"evidence"`
}

// Kinds of evidence for an output word (Word.Evidence).
const (
	EvidenceDictionary = "dictionary"
	EvidenceExample    = "example"
	EvidenceCorpus     = "corpus"
	EvidenceNone       = "none"
)

// Result is a translation and the evidence behind it.
type Result struct {
	Input           string `json:"input"`
	Transliteration string `json:"transliteration"`
	Words           []Word `json:"words"`
	// Confidence is, in [0, 1], the share of Words backed by what was
	// retrieved for this request (Evidence "dictionary" or "example") times
	// the share of the input's content words that are matched in Coverage.
	// It measures support, not correctness: grammar and word order are not
	// checked, and a supported word can still be the wrong form.
	Confidence float64 `json:"confidence"`
	// AttestedShare is the share of Words that occur anywhere in the corpus.
	AttestedShare float64 `json:"attested_share"`
	// Coverage says, for each content word of the input, whether some
	// output word could be tied to it through the dictionary. An unmatched
	// word may be missing from the translation, or rendered by a word whose
	// dictionary entry has no gloss for it. Empty without the vector index.
	Coverage []Coverage `json:"coverage"`
	// Notes is the model's own comment on uncertain choices (may be empty).
	Notes string `json:"notes,omitempty"`
	// Corrected reports that the model's first answer used graphemes
	// outside the corpus alphabet and was asked to correct them.
	Corrected bool `json:"corrected,omitempty"`
	// Keywords are the German search terms used for retrieval.
	Keywords []string `json:"keywords"`
	// Examples are the corpus sentences given to the model.
	Examples []Hit `json:"examples"`
	// Glossary holds the dictionary entries given to the model.
	Glossary []Gloss `json:"glossary"`
	// Retrieval is "hybrid" (BM25 + vectors), "bm25" or "none"; RetrievalNote says
	// why vector search was not used when it is configured.
	Retrieval     string          `json:"retrieval"`
	RetrievalNote string          `json:"retrieval_note,omitempty"`
	Model         string          `json:"model"`
	Sources       []script.Source `json:"sources"`
}

// Coverage is one content word of the input and the output words whose
// dictionary entry has it as a gloss.
type Coverage struct {
	Term    string   `json:"term"`
	Matched bool     `json:"matched"`
	Words   []string `json:"words,omitempty"`
}

// Gloss is a dictionary entry given to the model.
type Gloss struct {
	ID      string `json:"id"`
	Source  string `json:"source"`
	Lemma   string `json:"lemma"`
	English string `json:"en,omitempty"`
	// EnglishSource names where English comes from when it is not Source.
	EnglishSource string  `json:"en_source,omitempty"`
	German        string  `json:"de,omitempty"`
	POS           string  `json:"pos,omitempty"`
	Score         float64 `json:"score"`
	// Match is "exact" (Term, a word of the input, equals one of the
	// entry's glosses) or "similar" (nearest by embedding).
	Match string `json:"match,omitempty"`
	Term  string `json:"term,omitempty"`
	// Count is how often the lemma occurs in the lemmatized corpus.
	Count int `json:"count"`
}

// TLASource describes the retrieval corpus for attribution.
func TLASource() script.Source { return sourceInfo("tla") }

func sourceInfo(key string) script.Source {
	s, ok := source.Get(key)
	if !ok {
		return script.Source{ID: key}
	}
	return script.Source{ID: s.Key, Name: s.Name, URL: s.Homepage, License: s.License, Attribution: s.Attribution}
}

const keywordPrompt = `You help search a corpus of Ancient Egyptian texts whose translations are in German.
Given English text, reply with a JSON object {"keywords": [...]} listing up to 8 German words that a
German translation of the text would contain: nouns in the nominative singular, verbs in the infinitive
("geben", never "gibt" or "gab") and adjectives in their base form, without articles. Reply with the JSON object only.`

const translatePrompt = `You translate English into Middle Egyptian (Earlier Egyptian). Write the result in
the transliteration conventions of the Thesaurus Linguae Aegyptiae, exactly as in the example sentences:
words separated by single spaces, suffix pronouns as separate words beginning with "=", no hieroglyphs,
no punctuation, no brackets. For each word of the text, use the dictionary entry listed for it when
there is one, inflected as in the examples. Prefer words and constructions that occur in the examples.
Reply with a JSON object {"transliteration": "...", "notes": "..."}, where notes is one short English
sentence about uncertain choices or words that have no Egyptian equivalent.`

// alphabetPrompt lists the corpus alphabet (Index.Alphabet).
const alphabetPrompt = `
Write only with these letters and marks, as the corpus does (yod is "ꞽ", never "i", "j" or "y" for it): `

// correctionPrompt asks the model to rewrite words with foreign graphemes.
const correctionPrompt = `These words use letters that the Thesaurus Linguae Aegyptiae never writes: %s.
Rewrite them using only the allowed letters and marks, and reply with the corrected JSON object
{"transliteration": "...", "notes": "..."}.`

// Translate translates English text.
func (t *Translator) Translate(ctx context.Context, text string) (*Result, error) {
	return t.TranslateFrom(ctx, "English", text, t.opts.Exclude)
}

// TranslateModel is Translate with a specific backend model, for servers that
// host several pulled models (e.g. Ollama). An empty model uses the configured
// default. It requires the backend to be a *Client.
func (t *Translator) TranslateModel(ctx context.Context, text, model string) (*Result, error) {
	if t == nil {
		return nil, errNoTranslator
	}
	if model == "" {
		return t.Translate(ctx, text)
	}
	c, ok := t.llm.(*Client)
	if !ok {
		return nil, ErrModelOverride
	}
	cc := *c
	cc.Model = model
	cp := *t
	cp.llm = &cc
	cp.opts.Model = model
	return cp.TranslateFrom(ctx, "English", text, cp.opts.Exclude)
}

// TranslateFrom translates text written in lang ("English" or "German"),
// with exclude (may be nil) hiding documents from retrieval. Evaluation uses
// it to translate held-out sentences without retrieving their own text.
func (t *Translator) TranslateFrom(ctx context.Context, lang, text string, exclude func(*Doc) bool) (*Result, error) {
	if t == nil {
		return nil, errNoTranslator
	}
	if !utf8.ValidString(text) {
		return nil, ErrInvalidUTF8
	}
	text = strings.TrimSpace(norm.NFC.String(text))
	if text == "" {
		return nil, ErrEmptyInput
	}

	var keywords []string
	if !t.opts.NoRetrieval {
		var err error
		keywords, err = t.keywords(ctx, text)
		if err != nil {
			return nil, err
		}
	}
	hits, glossary, retrieval, note := t.retrieve(ctx, text, keywords, exclude)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if note != "" && t.opts.RequireRetrieval {
		return nil, fmt.Errorf("retrieval fallback invalidates evaluation: %s", note)
	}

	messages := t.Prompt(lang, text, hits, glossary)
	ans, err := t.ask(ctx, messages)
	if err != nil {
		return nil, err
	}

	// One correction round when the answer uses graphemes the corpus never
	// writes: those words would fail in the G2P and script stages. The
	// corrected answer is kept only if it is better.
	corrected := false
	if bad := t.foreignWords(ans.translit); len(bad) > 0 {
		retry := append(messages,
			Message{Role: "assistant", Content: ans.reply},
			Message{Role: "user", Content: fmt.Sprintf(correctionPrompt, strings.Join(bad, ", "))},
		)
		again, err := t.ask(ctx, retry)
		switch {
		case err == nil && len(t.foreignWords(again.translit)) < len(bad):
			ans, corrected = again, true
		case err != nil && !errors.Is(err, ErrModelOutput):
			return nil, err
		}
	}
	return t.result(text, ans, corrected, keywords, hits, glossary, retrieval, note), nil
}

// Prompt builds the translation request for text in the source language
// lang ("English"; fine-tuning data also uses "German"): system prompt with
// the corpus alphabet, then glossary, examples and the text. Inference and
// the fine-tuning export share it, so their prompts cannot drift apart.
func (t *Translator) Prompt(lang, text string, hits []Hit, glossary []Gloss) []Message {
	var user strings.Builder
	meaning := func(g Gloss) string {
		m := g.English
		if g.German != "" {
			m = strings.TrimPrefix(m+" / "+g.German, " / ")
		}
		return oneLine(m)
	}
	var exact, similar []Gloss
	for _, g := range glossary {
		if g.Match == MatchExact {
			exact = append(exact, g)
		} else {
			similar = append(similar, g)
		}
	}
	if len(exact) > 0 {
		user.WriteString("Dictionary entries for words of the text (word → lemma: English / German meaning):\n")
		for _, g := range exact {
			fmt.Fprintf(&user, "- %s → %s: %s\n", g.Term, g.Lemma, meaning(g))
		}
		user.WriteString("\n")
	}
	if len(similar) > 0 {
		user.WriteString("Dictionary entries (lemma: English / German meaning):\n")
		for _, g := range similar {
			fmt.Fprintf(&user, "- %s: %s\n", g.Lemma, meaning(g))
		}
		user.WriteString("\n")
	}
	if len(hits) > 0 {
		user.WriteString("Example sentences from Egyptian text corpora (German translation → transliteration):\n")
		for i, h := range hits {
			fmt.Fprintf(&user, "%d. %s → %s\n", i+1, oneLine(h.Translation), promptForm(h.Transliteration))
		}
		user.WriteString("\n")
	}
	fmt.Fprintf(&user, "%s: %s", lang, text)

	system := translatePrompt
	if alpha := t.index.Alphabet(); len(alpha) > 0 {
		system += alphabetPrompt + strings.Join(alpha, " ")
	}
	return []Message{
		{Role: "system", Content: system},
		{Role: "user", Content: user.String()},
	}
}

func (t *Translator) result(text string, ans answer, corrected bool, keywords []string, hits []Hit, glossary []Gloss, retrieval, note string) *Result {
	translit := ans.translit

	res := &Result{
		Input:           text,
		Transliteration: translit,
		Notes:           ans.notes,
		Corrected:       corrected,
		Keywords:        keywords,
		Examples:        hits,
		Glossary:        glossary,
		Retrieval:       retrieval,
		RetrievalNote:   note,
		Model:           t.opts.Model,
		Sources:         usedSources(hits, glossary),
	}
	if res.Examples == nil {
		res.Examples = []Hit{}
	}
	if res.Glossary == nil {
		res.Glossary = []Gloss{}
	}
	inExamples := map[string]bool{}
	for _, h := range hits {
		for _, w := range strings.Fields(promptForm(h.Transliteration)) {
			inExamples[w] = true
		}
	}
	exactID, exactLemma := map[string]bool{}, map[string][]string{}
	for _, g := range glossary {
		if g.Match == MatchExact {
			exactID[g.ID] = true
			l := norm.NFC.String(g.Lemma)
			exactLemma[l] = append(exactLemma[l], g.ID)
		}
	}
	attested, supported := 0, 0
	for _, w := range strings.Fields(translit) {
		n := t.index.FormCount(w)
		word := Word{Form: w, Attested: n > 0, Count: n, Foreign: t.index.Foreign(w), Evidence: EvidenceNone}
		form := tla.NormalizeForm(w)
		if id := t.index.FormLemma(w); id != "" {
			word.LemmaID = "aed:" + id
			if e, ok := t.gloss.Entry(word.LemmaID); ok {
				word.Lemma = e.Translit
				if word.Gloss = e.English; word.Gloss == "" {
					word.Gloss = e.German
				}
			}
		}
		if ids := exactLemma[form]; word.Lemma == "" && len(ids) > 0 {
			// Not in the lemmatized corpus under this form, but written
			// exactly like a matched dictionary entry.
			if e, ok := t.gloss.Entry(ids[0]); ok {
				word.LemmaID, word.Lemma = e.ID, e.Translit
				if word.Gloss = e.English; word.Gloss == "" {
					word.Gloss = e.German
				}
			}
		}
		switch {
		case exactID[word.LemmaID] || len(exactLemma[form]) > 0:
			word.Evidence = EvidenceDictionary
		case inExamples[form]:
			word.Evidence = EvidenceExample
		case n > 0:
			word.Evidence = EvidenceCorpus
		}
		if n > 0 {
			attested++
		}
		if word.Evidence == EvidenceDictionary || word.Evidence == EvidenceExample {
			supported++
		}
		res.Words = append(res.Words, word)
	}
	res.Confidence = float64(supported) / float64(len(res.Words))
	res.Coverage = []Coverage{}
	if t.gloss != nil {
		matched := 0
		for _, term := range ContentWords(text) {
			c := Coverage{Term: term}
			for _, w := range res.Words {
				// The word's usual lemma, or a matched dictionary entry
				// written exactly like the word.
				ids := append([]string{w.LemmaID}, exactLemma[tla.NormalizeForm(w.Form)]...)
				for _, id := range ids {
					if id != "" && t.gloss.Means(id, term) {
						c.Words = append(c.Words, w.Form)
						break
					}
				}
			}
			if c.Matched = len(c.Words) > 0; c.Matched {
				matched++
			}
			res.Coverage = append(res.Coverage, c)
		}
		if len(res.Coverage) > 0 {
			res.Confidence *= float64(matched) / float64(len(res.Coverage))
		}
	}
	res.AttestedShare = float64(attested) / float64(len(res.Words))
	return res
}

// rrfK is the rank offset of reciprocal-rank fusion (the usual 60).
const rrfK = 60

// retrieve finds the examples and glossary for text: BM25 over the German
// keywords and, when configured, vector search over the English text.
// Vector search is an aid: if embedding fails, retrieval falls back to BM25
// and says why.
func (t *Translator) retrieve(ctx context.Context, text string, keywords []string, exclude func(*Doc) bool) ([]Hit, []Gloss, string, string) {
	if t.opts.NoRetrieval {
		return nil, nil, "none", ""
	}
	if t.opts.Vectors == nil || t.opts.Embedder == nil {
		return t.bm25(keywords, exclude, t.opts.Examples), nil, "bm25", ""
	}
	vecs, err := t.opts.Embedder.Embed(ctx, []string{t.opts.Vectors.ManifestInfo().QueryText(text)})
	if err != nil || len(vecs) == 0 {
		return t.bm25(keywords, exclude, t.opts.Examples), nil, "bm25", fmt.Sprintf("vector search unavailable: %v", err)
	}
	// Fusion gets a longer BM25 list to rank against the vector hits.
	hits, glossary, err := t.retrieveVector(ctx, vecs[0], text, keywords, t.bm25(keywords, exclude, 2*t.opts.Examples), exclude)
	if err != nil {
		return t.bm25(keywords, exclude, t.opts.Examples), nil, "bm25", fmt.Sprintf("vector search unavailable: %v", err)
	}
	return hits, glossary, "hybrid", ""
}

// bm25 returns up to k TLA sentences ranked by German keywords (Index.Search);
// exclude sees each hit as a Doc (transliteration and translation only).
func (t *Translator) bm25(keywords []string, exclude func(*Doc) bool, k int) []Hit {
	if exclude == nil {
		return t.index.Search(keywords, k)
	}
	var out []Hit
	for _, h := range t.index.Search(keywords, k+8) {
		if exclude != nil && exclude(&Doc{Kind: KindSentence, Source: h.Source, Translit: h.Transliteration, German: h.Translation}) {
			continue
		}
		if out = append(out, h); len(out) == k {
			break
		}
	}
	return out
}

// minSimilarGloss is how many glossary places stay reserved for entries
// found by meaning when exact matches fill the glossary.
const minSimilarGloss = 3

// retrieveVector searches the vector index with an embedded query and fuses
// the sentences with the BM25 and matched-lemma rankings. The glossary lists
// dictionary entries whose gloss is exactly a word of text or a keyword (GlossIndex)
// first, then the entries nearest by embedding.
func (t *Translator) retrieveVector(ctx context.Context, q []float32, text string, keywords []string, bm25 []Hit, exclude func(*Doc) bool) ([]Hit, []Gloss, error) {
	k := t.opts.Examples
	sentences, err := searchVectors(ctx, t.opts.Vectors, q, 2*k, func(d *Doc) bool {
		return d.Kind == KindSentence && t.stageOK(d.Stage) && (exclude == nil || !exclude(d))
	})
	if err != nil {
		return nil, nil, err
	}
	entries, err := searchVectors(ctx, t.opts.Vectors, q, t.opts.Glossary, func(d *Doc) bool {
		return d.Kind == KindLexicon && d.Stage != "coptic" && (exclude == nil || !exclude(d))
	})
	if err != nil {
		return nil, nil, err
	}
	var glossary []Gloss
	seen := map[string]bool{}
	if !t.opts.NoExactGloss {
		glossary = t.gloss.Lookup(text, keywords, 2, t.opts.Glossary, exclude)
		for _, g := range glossary {
			seen[g.ID] = true
		}
	}
	similar := max(minSimilarGloss, t.opts.Glossary-len(glossary))
	for _, e := range entries {
		if similar == 0 {
			break
		}
		if seen[e.ID] {
			continue
		}
		similar--
		n := 0
		if aed, ok := strings.CutPrefix(e.ID, "aed:"); ok {
			n = t.index.LemmaCount(aed)
		}
		glossary = append(glossary, Gloss{ID: e.ID, Source: e.Source, Lemma: e.Translit, English: e.English, EnglishSource: e.EnglishSource,
			German: e.German, POS: e.POS, Score: e.Score, Match: MatchSimilar, Count: n})
	}
	return fuse(bm25, sentences, k, t.lemmaExamples(glossary, exclude, 2*k)), glossary, nil
}

// stageOK keeps sentences that can serve as Middle Egyptian examples: the
// earlier stage, and texts whose stage the source does not settle.
func (t *Translator) stageOK(stage string) bool { return stage == "earlier" || stage == "" }

// fuse merges the BM25, vector and extra rankings by reciprocal-rank fusion and
// returns the k best; the same sentence across rankings appears once.
func fuse(bm25 []Hit, vec []ScoredDoc, k int, extra ...[]ScoredDoc) []Hit {
	type entry struct {
		hit   Hit
		score float64
		order int
	}
	byKey := map[string]*entry{}
	var list []*entry
	add := func(h Hit, rank int) {
		key := promptForm(h.Transliteration) + "|" + oneLine(h.Translation)
		e := byKey[key]
		if e == nil {
			e = &entry{hit: h, order: len(list)}
			byKey[key] = e
			list = append(list, e)
		}
		e.score += 1 / float64(rrfK+rank+1)
	}
	for i, h := range bm25 {
		add(h, i)
	}
	for _, ranking := range append([][]ScoredDoc{vec}, extra...) {
		for rank, doc := range ranking {
			add(Hit{Example: Example{ID: doc.ID, Source: doc.Source, Stage: doc.Stage, Transliteration: doc.Translit,
				Translation: doc.German, Date: doc.Date}}, rank)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].score > list[j].score })
	out := make([]Hit, 0, min(k, len(list)))
	for _, e := range list[:min(k, len(list))] {
		h := e.hit
		h.Score = e.score
		out = append(out, h)
	}
	return out
}

// usedSources lists the attribution of every source the result drew on,
// TLA first.
func usedSources(hits []Hit, glossary []Gloss) []script.Source {
	keys := []string{"tla"}
	seen := map[string]bool{"tla": true}
	add := func(k string) {
		if k != "" && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	for _, h := range hits {
		add(h.Source)
	}
	for _, g := range glossary {
		add(g.Source)
		add(g.EnglishSource)
	}
	out := make([]script.Source, len(keys))
	for i, k := range keys {
		out[i] = sourceInfo(k)
	}
	return out
}

type answer struct {
	reply, translit, notes string
}

// ask runs one translation request and parses the reply.
func (t *Translator) ask(ctx context.Context, messages []Message) (answer, error) {
	reply, err := t.llm.Chat(ctx, messages, ChatOptions{JSON: true, MaxTokens: 2048})
	if err != nil {
		return answer{}, err
	}
	var out struct {
		Transliteration string `json:"transliteration"`
		Notes           string `json:"notes"`
	}
	if err := decodeObject(reply, &out); err != nil {
		return answer{}, fmt.Errorf("%w: %v", ErrModelOutput, err)
	}
	translit := cleanTransliteration(out.Transliteration)
	if translit == "" {
		return answer{}, ErrModelOutput
	}
	return answer{reply: reply, translit: translit, notes: strings.TrimSpace(out.Notes)}, nil
}

// foreignWords describes the words of translit that use graphemes outside
// the corpus alphabet, e.g. `ḥi ("i")`.
func (t *Translator) foreignWords(translit string) []string {
	var out []string
	for _, w := range strings.Fields(translit) {
		if f := t.index.Foreign(w); len(f) > 0 {
			out = append(out, fmt.Sprintf(`%s ("%s")`, w, strings.Join(f, `", "`)))
		}
	}
	return out
}

// keywords asks the model for German search terms. Retrieval is an aid, so
// an unparsable reply yields no keywords rather than an error; a failed
// request is still an error.
func (t *Translator) keywords(ctx context.Context, text string) ([]string, error) {
	reply, err := t.llm.Chat(ctx, []Message{
		{Role: "system", Content: keywordPrompt},
		{Role: "user", Content: text},
	}, ChatOptions{JSON: true, MaxTokens: 512})
	if err != nil {
		return nil, err
	}
	var out struct {
		Keywords []string `json:"keywords"`
	}
	if decodeObject(reply, &out) != nil {
		return []string{}, nil
	}
	keywords := []string{}
	seen := map[string]bool{}
	for _, k := range out.Keywords {
		k = strings.TrimSpace(norm.NFC.String(k))
		if k != "" && !seen[strings.ToLower(k)] && len(keywords) < 8 {
			seen[strings.ToLower(k)] = true
			keywords = append(keywords, k)
		}
	}
	return keywords, nil
}

// cleanTransliteration normalizes a model's transliteration: NFC, single
// spaces, and no sentence punctuation (which the TLA does not use and the
// script and G2P stages reject). Periods are kept: they separate morphemes.
func cleanTransliteration(s string) string {
	s = norm.NFC.String(s)
	s = strings.Map(func(r rune) rune {
		switch r {
		case ',', ';', ':', '!', '?', '"', '“', '”', '(', ')', '[', ']', '⸢', '⸣', '〈', '〉':
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// promptForm shows a corpus transliteration the way the model should write:
// editor's brackets removed (tla.NormalizeForm), one line.
func promptForm(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		words[i] = tla.NormalizeForm(w)
	}
	return strings.Join(words, " ")
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
