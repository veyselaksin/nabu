# Sourced Egyptian pronunciation

Implemented 2026-11-27. This work replaces the unsourced `egy-allen` runtime
rules. It implements pronunciation, not translation correctness or a trained voice.

## Modes and evidence

`egy-egyptological` is the default modern reading convention, **not historical
Egyptian**. The factual letter values and independently implemented vowel
insertion follow [Wiktionary's pronunciation appendix](https://en.wiktionary.org/wiki/Appendix:Egyptian_pronunciation#Egyptological_pronunciation),
Consonants (conventional column) and Egyptological pronunciation, checked
2026-11-27. The Lua implementation was not ported. Each YAML mapping cites
its source. TLA yod spellings ꞽ/i̯ normalize to j, and ḳ to q.

The selected variant uses vocalic w throughout and omits optional glottal
stops. It inserts /ɛ/ into consonant clusters, treats a single sonorant with
an initial vowel, and handles the explicitly documented ꜥnḫ exception.
Explicit s- and .w/-w affixes are handled separately; the optional exclusion
of feminine -t is not used. Equals signs separate suffix readings; periods
join an ending's letters to the stem. Explicit X-X reduplication repeats the
reading. Unmarked morphological structure is not guessed. Other hyphens,
.PL/.DU, damaged-text marks and unsupported letters are rejected,
not silently omitted. These limits explain the coverage gap below.

Version 1.0.1 also supports the TLA's secondary alif `ʾ`, as in `tʾ`
(bread), using the same conventional /ɑ/ as `ꜣ`. This follows
[Werning (2015), §3(1), paragraph after the consonant table](https://edoc.hu-berlin.de/handle/18452/14302),
which specifies a short a for this placeholder. Words containing it link
to that source. This is a reading convention, not a historical sound claim;
historical lookup still preserves the distinction. Regression input
`tʾ ḥnq.t` now converts to `tɑ ħɛnkɛt` rather than `unknown_grapheme`.

`egy-historical` uses the existing merged corpus's Wiktionary readings labeled
exactly “Middle Egyptian, c. 1700 BCE”. It preserves entry URLs, source,
label and CC-BY-SA-4.0 attribution. The corpus join already excludes
ambiguous spelling/part-of-speech joins. Lookup normalizes only the yod/q
aliases above and Unicode NFC; endings and separators remain significant.
No Coptic backprojection, generated vowels or conventional fallback is used.

A unique reading resolves a word. Distinct readings produce alternatives;
missing entries and readings containing unresolved V, optional parentheses,
variation marks or deletion symbols remain unresolved. Even resolved entries
are uncertain reconstructions. A complete multiword result concatenates
word readings; it does not reconstruct historical connected speech.

## Usage and migration

```sh
go run ./g2p/cmd/nabu-g2p 'ꜥnḫ ḥtp nfr'
# ɑːnx ħɛtɛp nɛfɛr

go run ./g2p/cmd/nabu-g2p --mode egy-historical \
  --lexicon "$MODELS_ROOT/projects/nabu/datasets/corpus/egy/lexicon.jsonl" \
  --json 'nfr'
```

Rebuild existing data with `nabu-data build-corpus` to add original entry
URLs (`source_ref`). Old entries without this provenance are excluded.
`make run-api` automatically uses the merged lexicon when present;
`NABU_PRONUNCIATION_LEXICON` overrides its path. An explicitly configured
invalid or obsolete dataset fails startup with a rebuild message. Without a
dataset, the API lists historical mode as unavailable and returns 503 on use.
The web selector disables unavailable modes.

`POST /v1/g2p` retains text/ruleset input and adds complete/words output.
Words carry form, status and pronunciation alternatives with provenance.
Combined `ipa` is empty when any word is unresolved or ambiguous. `/v1/speak`
rejects incomplete results before synthesis. The frontend shows alternatives
and links, and disables speaking a known incomplete result. CLI JSON exposes
partial results; plain output exits unsuccessfully for incomplete readings.
Custom YAML without `reading` retains literal conversion and legacy CLI JSON.
The removed `egy-allen` runtime ID receives a migration explanation; it is
never silently aliased. Its original YAML remains only as an archival test fixture.

## Measured coverage

Local rebuilt corpus, 2026-11-27, Egyptological v1.0.0 (before secondary-alif support):
33,417 AED entries (Coptic excluded).
Counts are per entry, including repeated forms, **not accuracy scores**.

| Mode | Resolved | Ambiguous | Unresolved | Unsupported input |
| --- | ---: | ---: | ---: | ---: |
| Egyptological | 19,671 | 0 | 0 | 13,746 |
| Historical | 872 | 146 | 32,399 | 0 |

Reproduce either row with:

```sh
go run ./g2p/cmd/nabu-g2p --mode egy-historical \
  --lexicon "$MODELS_ROOT/projects/nabu/datasets/corpus/egy/lexicon.jsonl" --coverage
# Replace mode with egy-egyptological for conventional coverage.
```

The strict merged lexicon does not contain every Wiktionary headword. For
example, nfr resolves historically but ꜥnḫ does not in this corpus; conventional
mode supports both. Expanding historical coverage requires reviewed lexical
joins, not removing the ambiguity safeguards.

Tests cover independent rule expectations, Unicode equivalence, morphology
boundaries, unsupported annotations, stage filtering, provenance requirements,
ambiguous and incomplete output, API availability and migration. Matching a
source convention does not establish ancient pronunciation accuracy. A trained
voice remains a separate task; the current smoke model still produces tones.
