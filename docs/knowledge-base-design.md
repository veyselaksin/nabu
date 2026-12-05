# Knowledge base and retrieval: comparison and design (Phase 2)

Status 2026-11-23: the vector-store comparison (section 1) and the
embedding-model comparison on dictionary entries (section 2) are measured;
both keep what is there. Lemma-driven sentence retrieval is now implemented;
its translation-quality impact has not yet been measured.
Sections 3 to 6 are the design; section 5 says which parts of it are built.

## 1. Vector store

### What the store has to do

- Hold about 126,000 vectors of 512 dimensions today (Egyptian). Sumerian,
  Akkadian and Hittite will add records, mostly sentences and lexicon
  entries; a few hundred thousand more is a reasonable guess, not a measurement.
- Filter by metadata on every query (kind, language, stage, source).
- Be called from Go, in the API process, with no Python at request time.
- Live under `$MODELS_ROOT`, start with `./start.sh`, and be rebuilt from the
  corpus by one resumable command.

### Measured on this machine (Apple M4, 16 GB)

Same data for every store: the real index (125,879 × 512), 200 queries, top
10 among lexicon entries that are not Coptic (33,412 of the documents pass
the filter). Recall is against exact search.

| Store (version) | How it runs | Ingest | On disk | p50 | p95 | recall@10 |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Exact search, NumPy (reference) | in process | – | 129 MB | 1.2 ms | 1.3 ms | 1.000 |
| LanceDB 0.41, no index | embedded (Python) | 0.8 s | 258 MB | 28.1 ms | 30.1 ms | 1.000 |
| LanceDB 0.41, IVF_PQ, default search settings | embedded (Python) | 15.7 s | 268 MB | 3.4 ms | 6.2 ms | 0.455 |
| Chroma 1.5.9, HNSW | embedded (Python) | 26.6 s | 333 MB | 52.9 ms | 71.0 ms | 0.988 |
| Milvus Lite 3.2.2, default index | embedded (Python) | 15.8 s | 335 MB | 1,402 ms | 2,085 ms | 1.000 |
| Qdrant 1.20.2, HNSW, payload indexes | separate server, HTTP | 14.2 s | 353 MB | 1.1 ms | 1.4 ms | 0.978 |

Every store was run with its defaults; none was tuned. LanceDB's IVF_PQ
recall and Milvus Lite's latency would both improve with tuning, so read
those two rows as "what you get out of the box", not as limits. pgvector was
not measured: it needs a PostgreSQL server, and installing a system service
was outside what had been agreed. The benchmark script and its environment
are in `$MODELS_ROOT/apps/nabu-vdb-bench/` (not part of the repository).

The current Go implementation, measured separately with
`go test ./translate -bench VectorSearchReal` (single-threaded, float32 in
memory, loaded from float16 on disk in 0.8 s, 293 MB heap):

| Query | Time per query |
| --- | ---: |
| top 10 lexicon entries, filtered | 12.5 ms |
| top 16 earlier-stage sentences, filtered | 23.9 ms |
| top 10, no filter | 45.2 ms |

For scale: one translation makes two or three calls to a local 4B language
model, which take seconds each.

### Comparison

| | Setup for Nabu | Called from Go | Metadata filter | Keyword / hybrid search | License |
| --- | --- | --- | --- | --- | --- |
| Flat file, in process (legacy compatibility) | none: two files under the data root | native | a Go function per query | Nabu's own BM25 and exact lookups, fused in Go | Nabu (Apache-2.0) |
| Qdrant (current) | one more server process in `start.sh` and compose | REST client in `translate/qdrant.go` | yes, indexed | cosine vectors with payload-backed documents; Go fusion remains authoritative | Apache-2.0 |
| pgvector | PostgreSQL server plus extension | through any PostgreSQL driver | SQL | PostgreSQL full-text search, combined in SQL | PostgreSQL |
| LanceDB | embedded, but in Python, TypeScript or Rust | no official Go SDK known | SQL-like | full-text index and hybrid queries | Apache-2.0 |
| Chroma | embedded only in Python; otherwise a server | community client, against the server | yes | limited | Apache-2.0 |
| Milvus Lite | embedded only in Python; otherwise a full Milvus server | client exists for the server, not for Lite | yes | sparse and hybrid in full Milvus | Apache-2.0 |

The "Called from Go" and "Keyword / hybrid" columns are from the projects'
documentation as recalled, not from tests run here. Check them again before
adopting any of these.

### Decision

**Use Qdrant behind the `translate.VectorStore` interface.** The local flat
index remains only as a compatibility implementation for tests and offline
fixtures; production indexing and serving use Qdrant.

- At this size exact search is fast enough by two orders of magnitude next
  to the language model, and it is the only option that is exact.
- The three embedded stores are embedded only for Python. From Go they mean
  a server or a foreign-function bridge, which is the complexity "embedded
  and simple" was meant to avoid.
- What made retrieval better today was an exact dictionary lookup, not a
  different store. The hybrid logic (exact, BM25, dense, fusion) is a few
  hundred lines of Go that are easy to test and to debug.
- The current search loop is plain scalar Go. The NumPy row shows the same
  exact search at 1.2 ms, so there is a tenfold reserve before any index is
  needed.

Revisit when any of these happens: more than about one million vectors,
filtered p95 above 100 ms, or a need to update the index while serving.
Qdrant is the production backend: fastest measured, indexed filters, and
an official Go client. Its cost is one more process to run and supervise.

Follow-up in the repository: the README still lists "PostgreSQL + pgvector"
as the vector store; it should say what the code does.

## 2. Embedding model

The index uses Qwen3-Embedding-0.6B (Apache-2.0, 512 of its dimensions,
through Ollama). It had been chosen without a comparison; this section is
that comparison, for dictionary entries.

### Setup (2026-11-21)

The 44,661 lexicon entries were embedded once per model into separate
indexes (no sentences), and `nabu-translate eval-glossary` ran on the
112-query set in both modes. Each index records how its model expects
queries: the Qwen3 instruction, `query: ` for E5 (documents get
`passage: `), plain text for BGE-M3. Without that, every model but Qwen3
would have been measured with the wrong query format.

| Model | License | Through | Dimensions |
| --- | --- | --- | ---: |
| Qwen3-Embedding-0.6B (`qwen3-embedding:0.6b`) | Apache-2.0 | Ollama library | 512 (current), 1024 |
| BGE-M3 (`bge-m3`) | MIT | Ollama library | 1024 |
| multilingual-e5-large (`jeffh/intfloat-multilingual-e5-large:f16`) | MIT (upstream) | community conversion on Ollama | 1024 |

The E5 build is a third-party conversion that was not checked against the
original weights; read its row as that build's result.

### Results

| Model | Mode | recall@1 | recall@5 | recall@10 | MRR |
| --- | --- | ---: | ---: | ---: | ---: |
| Qwen3, 512 | vector only | 28.6% | 64.3% | 79.5% | 0.439 |
| Qwen3, 1024 | vector only | 31.2% | 67.0% | 81.2% | 0.467 |
| BGE-M3 | vector only | **42.0%** | **71.4%** | **83.0%** | **0.553** |
| E5-large | vector only | 25.9% | 66.1% | 78.6% | 0.415 |
| Qwen3, 512 | exact gloss + vector | **67.9%** | 83.9% | **89.3%** | **0.748** |
| Qwen3, 1024 | exact gloss + vector | 67.0% | 83.9% | **89.3%** | 0.743 |
| BGE-M3 | exact gloss + vector | 67.0% | **84.8%** | 86.6% | 0.745 |
| E5-large | exact gloss + vector | 67.0% | 78.6% | 83.9% | 0.722 |

The Qwen3 512 rows reproduce the earlier measurement on the full index
(recall@5 differs by one query). One query is 0.9 points.

Paired on recall@1, vector only (sign test over the queries where the two
models disagree):

| Comparison | Wins | p |
| --- | --- | ---: |
| BGE-M3 vs Qwen3 512 | 27 to 12 | 0.024 |
| BGE-M3 vs Qwen3 1024 | 26 to 14 | 0.081 |
| Qwen3 1024 vs Qwen3 512 | 8 to 5 | 0.58 |
| E5-large vs Qwen3 512 | 16 to 19 | 0.74 |

### Decision

**Keep Qwen3-Embedding-0.6B at 512 dimensions.**

- In the mode translation uses (exact gloss lookup first), no model is
  better: recall@1 is set by the exact lookup, and below it BGE-M3 moves
  some answers up and drops four others (suffocation, bandager, offering,
  praise) out of the top 10. The protocol was to switch only for a model
  clearly better in both modes.
- BGE-M3 is the better model for vector search alone, by about 11 to 13
  points of recall@1. Most of that is not the dimension count: Qwen3 at
  1024 gains under 3 points over 512.
- Switching would double the index (1024 dimensions) and mean re-embedding
  all 125,879 documents for no gain in translation.

Revisit when vector search carries more of the load: queries the exact
lookup cannot answer (phrases, paraphrases), sentence retrieval (needs a
sentence query set first), or BGE-M3's sparse vectors as a replacement for
BM25. The four indexes and the reports are kept in
`$NABU_DATA_DIR/rag-compare/` and `$NABU_RUNS_DIR/retrieval/` (local only).

No transliteration-aware embedding model for Egyptian was found. The plan
does not depend on one: transliterated forms are matched exactly (section 4),
and embeddings only compare the English and German sides.

## 3. Record schema

One record type for everything retrievable. Fields marked * exist today.

| Field | Meaning |
| --- | --- |
| `id`* | stable, `<source>:<source id>` |
| `kind`* | `sentence`, `lexicon`, `grammar`, `phonology`, `convention` |
| `lang` | ISO 639-3: `egy`, `cop`, `sux`, `akk`, `hit` |
| `stage`* | language stage or dialect (`earlier`, `late`, `demotic`, `sahidic`, …); empty when the source does not settle it |
| `date`* | as given by the source |
| `translit`* | normalized transliteration (the project's convention for that language) |
| `translit_orig` | transliteration exactly as the source wrote it |
| `script` | hieroglyphs or cuneiform in Unicode, when the source has them |
| `text` | translations and glosses by language: `de`*, `en`*, `fr` |
| `text_origin` | `editor` or `machine` for each translation, so machine English is never mistaken for an edition |
| `lemmas` | lemma IDs of the tokens (sentences) or the entry's own ID (lexicon) |
| `source`* | key in `sources/registry.yaml` |
| `source_ref` | where in the source: text ID, line, page or section |
| `license` | SPDX identifier, copied from the registry at build time |
| `tier` | reliability tier, copied from the registry |
| `confidence` | `attested`, `reconstructed`, `conjectural` for the claim the record makes |

`license`, `tier` and `source_ref` travel with the record into every API
response, so an answer can say what each choice rests on and how far to trust it.

## 4. Chunking and retrieval per content type

| Content | Chunk | Retrieved by |
| --- | --- | --- |
| Lexicon | one entry, never split | exact gloss match (built), exact lemma match, then embedding of the glosses |
| Parallel text | one aligned sentence | BM25 on the translation, embedding of the translation, exact match on lemma IDs once the glossary has picked lemmas |
| Grammar | one section with its heading path | embedding and BM25 on the section text, filtered by phenomenon tags |
| Phonology | one rule or correspondence | exact match on the grapheme or phoneme; not embedded |
| Conventions | one rule of a transliteration system | exact match; not embedded |

Three changes to retrieval follow from the audit and from today's measurement:

1. **Lemma-driven examples (built 2026-11-23).** Exact glossary matches
   retrieve sentences containing those AED lemma IDs. The ranking favors
   more distinct matched lemmas, then shorter sentences, then corpus order;
   it is fused with BM25 and dense retrieval through RRF. Stage filters and
   evaluation exclusions apply to this ranking too. Existing indexes need
   `make rag-index` to carry the corpus lemma IDs into the index; unchanged
   embedding texts reuse their existing vectors. Translation-quality gains
   still need evaluation on held-out sentences.
2. **BM25 over the whole corpus**, not only TLA Earlier Egyptian.
3. **Stage as a filter with a known value.** Use the ORAEC metadata and the
   UD treebank's stage labels to settle the 32,969 unknown-stage AES
   sentences, or leave them out of Middle Egyptian retrieval.

A reranker is tried only after these, and kept only if it improves the
query-set numbers.

Open-access grammar text is the gap: no openly licensed Middle Egyptian
grammar was found in Phase 1. The `grammar` kind starts with what can be
derived from annotated data (the UD treebank's constructions with real
examples) and stays empty of prose until a licensed source exists.

## 5. Ingestion

Existing: pinned downloads with checksums (`nabu-data fetch`), a merge with
normalization and deduplication (`build-corpus`), a resumable index build
(`nabu-translate index`).

Built on 2026-11-17:

- loaders for Wiktionary and the ORAEC Coptic etymologies, joined into the
  AED lexicon entries (English where missing, labeled IPA, Coptic
  descendants; the join rule and its measured agreement are in
  `data/README.md`);
- a first quality report in the corpus manifest: per source what was
  dropped or skipped and why, and per lexicon source how many entries have
  English, German, a pronunciation or no gloss;
- index rebuilds that embed only new or changed texts: after the lexicon
  changed, the rebuild embedded 218 of 125,879 documents and took 20 s
  instead of about an hour.

To add:

- loaders for the ORAEC text metadata and the UD treebank, each writing
  records in the schema above;
- the rest of the quality report: characters outside the language's
  alphabet and length outliers;
- `translit_orig` kept alongside `translit` for every source that is
  normalized (AES, UD, Wiktionary);
- the Go registry generated from `sources/registry.yaml`, so that a source
  cannot be fetched unless its registry entry says `ingest`.

## 6. Transliteration normalization

One normalizer per language, with the target convention fixed per language.
For Egyptian the target is the TLA convention already in use (`ꞽ`, `i̯`,
`u̯`, `.` before endings, `=` before suffix pronouns). Known source
conventions to map: BBAW 2018 (AES, done), Tübingen/Schenkel (UD: `ś`, `č`,
`ṭ`, `č̣`, `ḳ`), English Wiktionary (`j`, no separators), and Manuel de
Codage ASCII (`A`, `a`, `H`, `x`, `X`, `S`, `T`, `D`). `LemmaKey` in
`translate/eval_gloss.go` is a first, lossy step toward comparing across
them and is used only for evaluation.
