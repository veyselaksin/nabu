package translate

import (
	"sort"
	"strings"
)

func indexLemmas(docs []Doc) map[string][]int {
	postings := map[string][]int{}
	for index, doc := range docs {
		if doc.Kind != KindSentence {
			continue
		}
		seen := map[string]bool{}
		for _, lemma := range doc.Lemmas {
			if lemma != "" && !seen[lemma] {
				postings[lemma] = append(postings[lemma], index)
				seen[lemma] = true
			}
		}
	}
	return postings
}

func (t *Translator) lemmaExamples(glossary []Gloss, exclude func(*Doc) bool, limit int) []ScoredDoc {
	if t.opts.NoLemmaExamples || limit <= 0 || len(t.lemmaDocs) == 0 {
		return nil
	}
	matches := map[int]int{}
	seen := map[string]bool{}
	for _, gloss := range glossary {
		if gloss.Match != MatchExact || seen[gloss.ID] {
			continue
		}
		seen[gloss.ID] = true
		for _, index := range t.lemmaDocs[gloss.ID] {
			matches[index]++
		}
	}
	type candidate struct {
		index int
		count int
		words int
	}
	docs := t.opts.Vectors.Docs()
	var ranked []candidate
	for index, count := range matches {
		doc := &docs[index]
		words := len(strings.Fields(doc.Translit))
		if !t.stageOK(doc.Stage) || words == 0 || words > maxExampleWords || doc.German == "" || (exclude != nil && exclude(doc)) {
			continue
		}
		ranked = append(ranked, candidate{index: index, count: count, words: words})
	}
	sort.Slice(ranked, func(left, right int) bool {
		if ranked[left].count != ranked[right].count {
			return ranked[left].count > ranked[right].count
		}
		if ranked[left].words != ranked[right].words {
			return ranked[left].words < ranked[right].words
		}
		return ranked[left].index < ranked[right].index
	})
	var hits []ScoredDoc
	for _, match := range ranked[:min(limit, len(ranked))] {
		hits = append(hits, ScoredDoc{Doc: docs[match.index], Score: float64(match.count)})
	}
	return hits
}
