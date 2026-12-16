# Nabu: agent briefing

## Current handoff — 2026-12-06

The hard rules in §0 still apply. The detailed narrative below preserves the
2026-11-27 handoff and contains historical state; use this update, current code,
and the linked implementation docs for phase status.

| Phase | Current state | Next exit criterion |
| --- | --- | --- |
| 0–1: audit and source research | Prior audit and research recorded below | Reverify source evidence before adding new data or linguistic rules |
| 2a: retrieval infrastructure | Qdrant and lemma-based example retrieval implemented | Measured translation benefit remains unproven |
| 2b: evaluation controls | Implemented 2026-12-06: explicit none/BM25/hybrid modes, lemma-ranking ablation, selected-data hash, machine-input labels and per-row retrieval evidence; backend failures invalidate evaluation by default | Audit held-out data and run comparable live baselines |
| 3: pronunciation and speech | Egyptological convention and lexicon-backed historical mode implemented; Nabra/Kokoro runtime support present | Remaining sourced consonant-only convention and speech-quality evaluation |
| 4: training | Tooling exists; gate still closed | A measured gap after retrieval and pronunciation evaluation |

Evaluation commands and limitations are in [translate/README.md](../translate/README.md#translation-evaluation-modes).
Use `make llm-eval RETRIEVAL=none`, `RETRIEVAL=bm25`, and
`RETRIEVAL=hybrid`, plus `NO_LEMMA=1` for the hybrid ablation. Legacy
`RAG=none` means BM25 and must not be described as a model-only baseline.
The none mode retains alphabet constraints and output correction; it measures
retrieval's contribution within the existing pipeline.

Next work, in order:

1. Audit the held-out set before using it to make a training decision. Raw TLA
   BM25 records have no text IDs, so same-text exclusion is incomplete there;
   exact-reference exclusion alone does not remove near-duplicate formulae.
   Vocabulary attestation also includes held-out forms and is diagnostic only.
2. Prepare/review evaluation metadata, including an explicit choice of editor
   German versus synthetic English. Add a metadata-only export so preparation
   does not require generating fine-tuning prompts.
3. Run the four comparable configurations, verify equal `dataset_sha256`,
   inspect retrieved examples and errors, and record live scores. On this turn
   the local Ollama endpoint was offline and the default
   `$MODELS_ROOT/projects/nabu/checkpoints/llm/data` directory was absent;
   no model-quality scores were produced.
4. Continue schema/provenance and stage filtering, measuring each retrieval
   change; then evaluate speech and revisit the training gate.

Pronunciation implementation details are in [docs/pronunciation.md](pronunciation.md).
Older statements below that pronunciation is unbuilt, Qdrant is only proposed,
or lemma retrieval is uncommitted are superseded. No commit or push is authorized
by a request to continue phases; leave changes for review.

Read this before touching the repository. It is a full handoff: what Nabu is,
the rules you must follow, the phase plan, what has been measured and decided,
what is uncommitted, and what to do next. Sources of truth are cited by path;
when this file and a cited file disagree, the cited file wins and this file
is stale.

---

## 0. Hard rules (do not break these)

1. **Heavy files live only on the external SSD.** `MODELS_ROOT="/Volumes/1TB SSD/OpenSourceModels"`
   (path contains a space: always quote). Models, weights, datasets, ML caches,
   Ollama models, training runs: never on the internal Mac disk, never
   `~/.cache`, `~/models`.
   - Before any download or install: `[ -d "/Volumes/1TB SSD/OpenSourceModels" ]`.
     If not mounted, **stop and tell the user**. Do not fall back.
   - Before downloading anything over ~1 GB: tell the user the name, size and
     destination path first.
   - Cache env vars (source of truth is the user's `models-env.zsh`; the
     Makefile mirrors it): `HF_HOME=$MODELS_ROOT/cache/hf`,
     `TORCH_HOME=$MODELS_ROOT/cache/torch`, `PIP_CACHE_DIR=$MODELS_ROOT/cache/pip`,
     `UV_CACHE_DIR=$MODELS_ROOT/cache/uv`,
     `UV_PYTHON_INSTALL_DIR=$MODELS_ROOT/apps/uv-python`,
     `OLLAMA_MODELS=$MODELS_ROOT/ollama` (`~/.ollama` is a symlink there).
   - Docker named volumes live on the internal disk: use bind mounts to `$MODELS_ROOT`.
2. **The agent shell does not have `MODELS_ROOT` set** (zshrc is not sourced).
   Export it explicitly before `make` or `uv`:
   `export MODELS_ROOT="/Volumes/1TB SSD/OpenSourceModels"`. An *unset*
   `MODELS_ROOT` silently falls back to `data/corpora/` and `runs/` inside the
   repo, which is wrong for this machine.
3. **Nabu artifact layout** under `$MODELS_ROOT/projects/nabu/`:
   - `datasets/<source-key>/` raw sources; `datasets/corpus/egy/` merged corpus;
     `datasets/rag/egy/` vector index; `datasets/rag-compare/` comparison indexes;
     `datasets/eval/` query sets; `datasets/tts/<name>` prepared TTS data.
   - `checkpoints/llm/data/` SFT export, `checkpoints/llm/<run>/` LoRA adapters,
     `checkpoints/vits/<lang>/` VITS checkpoints (+ `model.onnx`).
   - `training-runs/` logs, MLflow (`mlflow.db`, `mlruns/`), eval reports
     (`retrieval/`, later `llm/`).
   - Base models come from the shared `$MODELS_ROOT/cache/hf`; never copy them
     into the project.
   - Standalone tools go in `$MODELS_ROOT/apps/<tool>/` (e.g. `apps/nabu-vdb-bench/`).
4. **Licenses.** Only OSI-licensed code and weights that allow commercial use.
   No NC/ND data, no Llama/Gemma licenses, no GPL tools (no espeak-ng, even for
   labels). The user authorized permissively licensed pretrained TTS on
   2026-11-27; Nabra is now supported (see §6).
   Check every checkpoint individually (e.g. Qwen2.5-3B is custom-licensed,
   Qwen3-4B/8B are Apache-2.0).
5. **Share-alike data never goes in git.** Everything TLA/AES/AED/Coptic/
   Wiktionary-derived is CC BY-SA 4.0: corpus, lexicon, vector index, synthetic
   English, LoRA adapters stay local. Register a source (license verified, URL +
   SHA-256 pinned) before fetching it.
6. **Linguistic claims need sources** (CONTRIBUTING.md §1). Never present a
   reconstruction as fact; every pronunciation output carries the name of the
   convention it follows.
7. **Hardware:** Apple M4 Mac mini, 16 GB unified memory, no CUDA. Prefer MPS
   (`PYTORCH_ENABLE_MPS_FALLBACK=1`), fp16, models that fit ~12 GB. Flag
   CUDA-only dependencies (flash-attn, xformers, bitsandbytes) before installing.
8. **Git:** commit or push only when the user asks. Do not commit to `main`.
   No secrets (`.env`) in commits.
9. **Measure before changing.** The project's working method: a change to
   retrieval or translation is kept only if a measured number on a query/test
   set supports it. Record numbers, setup and dates in the docs.

---

## 1. What Nabu is

An open pipeline: **English → ancient language transliteration → original
script → IPA → speech**. Each stage runs on its own.

| Stage | Package | State |
| --- | --- | --- |
| Translation | `translate/` (Go), CLI `nabu-translate`, `POST /v1/translate` | LLM (`qwen3:4b-instruct` via Ollama or any OpenAI-compatible server) + hybrid RAG. Unchecked machine output. |
| Script | `script/` (Go), CLI `nabu-script`, `POST /render` | Attested spelling from TLA lexicon; sign-by-sign fallback marked unattested. |
| G2P | `g2p/` (Go), CLI `nabu-g2p`, `POST /g2p`, WASM build | Solid rule engine; **only one rule file, `egy-allen.yaml`, a placeholder** (see §5, Phase 4). |
| TTS | `tts/` (Go runtime on ONNX Runtime), `tts/train/` (Python preparation/VITS) | Pretrained Nabra Arabic donor voice installed; Egyptian readings experimental. Smoke tones remain for testing. |
| API | `api/` (Go, chi) | Routes: `GET /healthz`, `/rulesets`, `/voices`, `/v1/translator`; `POST /g2p`, `/render`, `/speak`, `/v1/translate`. |
| Web | `web/` (React + Vite + TS) | Demo on :5173, proxies to API :8080. |
| Data | `data/` (Go), CLI `nabu-data` | Pinned fetch, build-signs, build-lexicon, build-corpus. |
| Eval | `eval/` (Python stub, all `NotImplementedError`); real metrics are in Go (`nabu-translate eval`, `eval-glossary`) | See §4. |
| Fine-tuning | `translate/train/` (Python, mlx-lm LoRA), configs `smoke`/`full` | Tooling exists, never run for real. |

Languages: Middle Egyptian (`egy`) in progress. Sumerian, Akkadian, Hittite
planned; nothing built. Design rule: language-specific pieces (stage filter,
transliteration normalizer, alphabet, prompt) go behind a per-language
definition, so new languages add data and rules, not code paths.

**Architecture rule:** Go for everything that runs ("no Python at request
time"); Python only for training (`tts/train`, `translate/train`). Six Go
modules in `go.work` (api, data, g2p, script, translate, tts), Go 1.24; uv
workspace (`tts/train`, `eval`, `translate/train`), Python ≥3.11. CI
(`.github/workflows/ci.yml`): gofmt, vet, `go test -race`, WASM build, tidy,
ruff, pytest, TTS smoke train+export+Go integration, web license check+build,
data reproducibility, API Docker image.

Running: `./start.sh` (native: Ollama + API + web; `--no-llm` to skip Ollama).
`make help` lists targets; `make paths` shows where data goes. Key targets:
`corpus-fetch`, `corpus`, `embed-pull`, `rag-index`, `backfill-en`,
`llm-data`, `llm-train CONFIG=`, `llm-eval`, `llm-serve`, `tts-smoke`, `golden`,
`test`, `lint`.

---

## 2. Phase plan

Defined in `docs/audit-2026-11-16.md` §7 ("Proposed order"). The audit
names only Phase 0 and Phase 1; the knowledge-base doc calls the retrieval work
"Phase 2". So the numbering in practice is:

| Phase | Content | Status |
| --- | --- | --- |
| **0. Audit** | Inventory, weaknesses, risks, proposed layout | **Done** 2026-11-16 (`docs/audit-2026-11-16.md`) |
| **1. Source registry and research** | Every candidate source evaluated with license evidence; what can supply vocalization; which TTS checkpoints the license rules allow | **Done** 2026-11-16/17 (`sources/registry.yaml`, `sources/README.md`). Pronunciation follow-up research done 2026-11-21 (`reports/`, `research_notes/`, uncommitted, Turkish). |
| **2. Knowledge base and retrieval** (audit steps 2+3) | Gold sets and baselines; cheap retrieval fixes, each measured; vector-store and embedding comparisons; record schema; ingestion | **In progress** (`docs/knowledge-base-design.md`) |
| **3 / audit step 4. Pronunciation conventions and TTS investigation** | Replace `egy-allen`; three labeled conventions; vowel layer; TTS feasibility | Researched, **not built** |
| **4 / audit step 5. Training** | Fine-tuning proposal **only if a measured gap remains** after retrieval work | Not started (gate not reached) |

Audit step 2 ("gold sets and baselines with the current system, before
changing it") is **only partly done**: a 112-query glossary set exists, but
there is no translation baseline (LLM without retrieval vs with retrieval),
no sentence-retrieval query set, no grammar probes.

---

## 3. Phase 0 findings (audit) still relevant

Weaknesses (numbering as in the audit §2), with current status:

1. Pronunciation placeholder (`egy-allen.yaml`: conventional consonants, none
   from Allen, no vowels; `ꜥnḫ` → `ʕnχ`; misnamed). **Open.**
2. No trained voice; `tts/train/configs/full.yaml` assumes CUDA, batch 32,
   800k steps from scratch, empty donor list; no Common Voice downloaded. **Open.**
3. Nothing measured for translation; `checkpoints/llm/` empty, no eval report.
   **Open** (retrieval is now measured; translation is not).
4. Test set is not English→Egyptian: references are German-pivot; English only
   via `backfill-en` (not run; no `en.jsonl` in `datasets/corpus/egy/`); no
   expert-reviewed sentences. **Open.**
5. Stage contamination: 32,969 AES unknown-stage sentences treated as Middle
   Egyptian (3.5× TLA Earlier). **Open** (plan: settle with ORAEC metadata and UD stage labels, or exclude).
6. Retrieval unevaluated and lopsided. **Partly fixed**: exact gloss lookup
   added and measured; lemma-driven examples implemented (uncommitted); BM25
   still covers only TLA Earlier and still needs an extra LLM call for German keywords.
7. "Confidence" overstates. **Partly fixed**: now share of words with
   `dictionary`/`example` evidence × input coverage, per-word `gloss` and
   `evidence`; still checks no grammar; during eval the form list still contains test sentences (check).
8. Thin provenance schema (no license, tier, source_ref, translit_orig). **Open**; target schema in design doc §3.
9. Metrics split: chrF in Go, `eval/` Python stub. No chrF++, BLEU, grammar
   tests, TTS check. **Open.**
10. Docs drift. **Partly fixed**: README now says flat-file vector store.
    Still wrong: README layout says `eval/` is "Go metrics", language table
    omits Akkadian, still labels output `egy-allen`.

Other audit points: no single config file (`nabu.yaml` proposed, not built);
registry is YAML but Go still has its own hard-coded registry
(`data/source/source.go`) — generation from YAML not built; brief asked for
Python everywhere but the repo is deliberately Go (keep Go); Yale/Michigan
have no openly licensed Egyptian data (checked twice); open decisions in
`DATA_LICENSES.md` (share-alike for served outputs; committing sign
`corpus_count` frequencies).

Top risks: vocalization (hardest scholarly problem); TTS feasibility on this
machine; evaluation validity (German pivot, machine English, mixed stages);
tiny formulaic corpus (9k–33k clean Middle Egyptian sentences, memorization);
share-alike; uncommitted work.

Proposed layout (not yet built except `sources/`): `sources/registry.yaml`
(done), generated `sources/README.md`/NOTICE/DATA_LICENSES.md (not generated
yet), `kb/` (record schema, normalization, hybrid index, quality reports;
retrieval code to move here from `translate/`), `g2p/rules/` one file per
convention, `eval/` gold sets + harness with one implementation per metric,
`research/` (later), `nabu.yaml`.

---

## 4. Phase 1 results (sources)

`sources/registry.yaml` (899 lines): 43 sources, 26 ingest, 9 reference-only,
4 hold, 4 reject. Each entry: license + evidence URL, access, tier, decision.

Key conclusions (`sources/README.md`):
- **Vowels have an open, checkable basis:** ORAEC Coptic etymologies (CC0,
  1,695 lemmas → Coptic), Wiktionary Egyptian IPA labeled per entry (4,367
  "modern Egyptological", ~980 reconstructions each for Old/Middle/Late),
  Peust 1999 (free to read; cite for consonants).
- **English is the gap:** no openly licensed Middle Egyptian–English sentence
  corpus. English only at word level (AED 15,875 lemmas, Wiktionary ~4,100).
  Nederhof's St Andrews texts would help but have no stated license (hold: ask author).
- **Published TLA scores may be inflated** by formulaic repetition: a 2026
  preprint releases a decontaminated test set. **Read it before fixing Nabu's test set** (not done).
- **Permissive pretrained TTS exists:** IMS Toucan (Apache-2.0 code + weights).
  MMS-TTS, F5-TTS (NC) and XTTS (custom) rejected. Toucan not yet tested
  (IPA input without espeak-ng? size? Apple Silicon?). Note this conflicts with
  the former "no pretrained TTS weights" rule, lifted by the user on 2026-11-27.
  Nabra ONNX was selected instead; see §6.
- Cuneiform/Hittite are better supplied with English: ORACC JSON is CC0 with
  English; TLHdig covers most Hittite (transliteration only, treat as share-alike).

Downloaded under `datasets/` already (registry ingest): aed, aes, coptic-dict,
tla, tla-late, tla-demotic, unikemet, wiktionary-egy/cop/akk/hit/sux,
oraec-coptic-etymologies, oraec-raw, ud-egyptian-ujaen, ud-coptic-scriptorium,
ramses-trl, phoible, oracc, ebl-fragments, mtaac-gold, ud-akkadian-{pisandub,riao,mcong},
tlhdig, ud-hittite-hittb.
**Only 9 have Go loaders / are registered in `data/source/source.go`:** tla,
tla-late, tla-demotic, aes, aed, coptic-dict, unikemet, wiktionary-egy,
oraec-coptic-etymologies (oracc and cdli are listed but refused as unverified).
The rest are on disk but not used by any code.

Open checks: Nederhof license; CDLI commercial reuse; TLHdig CC BY vs CC BY-SA;
Peust 1999 reuse terms; Toucan feasibility; read the two recent Egyptian MT
papers in full; kaikki.org per-language files are deprecated upstream (move to
the all-languages dump, 2.9 GB, when they go).

### Pronunciation research (2026-11-21, uncommitted, in Turkish)

`reports/Mısırca telaffuz için açık kaynaklar.md` and
`research_notes/Mısırca telaffuz için açık kaynaklar/{consonants,vowels,convention_and_tools}.md`.
Recommendation:
- **Delete or rename `egy-allen.yaml`**; nothing should carry Allen's name
  without Allen's book. Replace with three labeled layers:
  1. `egy-egyptological.yaml`: the Egyptological reading convention. Values as
     facts from Wiktionary *Appendix:Egyptian pronunciation* and Werning 2015
     §3/§6; e-epenthesis re-implemented **clean-room** from the prose rule (do
     not port the Wiktionary Lua module line by line: that would make it CC
     BY-SA); `=` spoken separately, `.` joined; small sourced exception list
     (ꜥnḫ, ntf → entef, jmn → amen, ptḥ, sbk). Labeled "Egyptological convention
     (not a historical pronunciation)". Apache-2.0 reference: orthography2ipa `egy.json`.
  2. `egy-reconstructed-consonants.yaml`: consonant skeleton only, every rule
     citing Satzinger 2002 pp. 234–235 (and Peust 1999 pages once read), with
     `alt:` alternatives for d, ḏ, q, ꜥ, ꜣ, r, z, ṯ. No vowels, says so in its name.
  3. A **per-lemma vowel layer in the lexicon**, not a rule file: fields
     `ipa_reconstructed` + `provenance` (`wiktionary-me-1700`,
     `coptic-backprojected:<C-ID>:<dialect>`, `pattern-guess`, `none`); kept as
     a CC BY-SA data file separate from Apache code. ~567 headwords have
     Wiktionary "Middle Egyptian, c. 1700 BCE" IPA; ~3,000 "modern Egyptological"
     IPA become a **regression test** (reproduction, not accuracy).
- Label as uncertain: all Middle Egyptian vowels (esp. stress, length,
  unstressed quality), ꜣ, ꜥ, r, z, ẖ, ejective d/ḏ/q/g, ꞽ as /j/ vs /ʔ/, any
  pattern guess.
- **Human reading needed** (Heidelberg/HU Berlin "Anubis" bot protection blocked
  automated access): priority 1 — Peust 1999 scans 0100–0140 (esp. 0123, 0128)
  and 0046–0048; rights statement of the Peust record (is the "Public Domain
  Mark" real?); **verify whether Schenkel's *Tübinger Einführung* is CC BY-SA 4.0**
  (Propylaeum-Dok 5818/1485) — if yes, it is a CC-licensed primary basis.
  Priority 2–3: Schenkel 2002, Kammerzell 1998, Peust's dialect surveys and
  accent paper, Peust 1995, Satzinger 2002 p. 235 visually, Werning 2015 exercise keys.

---

## 5. Phase 2 (knowledge base and retrieval): measured and decided

Source: `docs/knowledge-base-design.md` (status 2026-11-23) and `translate/README.md`.

### Current corpus and index
- `nabu-data build-corpus` → `datasets/corpus/egy/{sentences,lexicon,manifest}.jsonl`:
  81,700 sentences, 44,700 lexicon entries (AED 33,417 + Coptic 11,283).
  By source/stage: AES unknown 32,969, AES earlier 23,695, TLA demotic 12,461,
  TLA earlier 9,216, TLA late 3,359. 19,352 have hieroglyphs. Translations German.
  AES converted to TLA v18 conventions (`aes.ConvertForm`: 96.1% of 15,932 tokens
  match TLA exactly on 5,600 shared sentences); intact sentences only; dedup
  TLA-first; TLA sentences also in AES get AES text ID for grouped splits.
- Lexicon enrichment (2026-11-17, commit e019985): Wiktionary joined only when
  unique spelling+POS on both sides → 1,434 joined (218 gain English, 1,421 a
  pronunciation), 1,687 left out as homonyms; 87% share a stem where both have
  English (a floor, not a review); 1,407 entries get Coptic descendants (ORAEC).
- Vector database: Qdrant collection `nabu_egy`, with 125,879 docs × 512 dims
  from `qwen3-embedding:0.6b`. The local `datasets/rag/egy/manifest.json`
  records compatibility metadata; vectors and document payloads live in Qdrant.

### Translation request flow (today)
1. LLM generates ≤8 German keywords → BM25 over **TLA Earlier only** (prefix
   match for terms ≥4 letters).
2. English embedded → dense search over sentences and lexicon; stage filter
   keeps `earlier` + unknown; no Coptic entries; sentences ≤40 words.
3. Glossary (≥10 entries): exact gloss match for each word, word pair and German
   keyword (ranked by TLA lemma frequency, ≤2 per word), rest (≥3) by embedding.
4. **New, uncommitted:** exact glossary matches pull sentences containing the
   same AED lemma IDs (rank: more distinct lemmas, then shorter, then corpus
   order); third ranking into RRF with BM25 and dense (k = 60). 8 examples.
5. LLM translates with glossary, examples, corpus alphabet (graphemes ≥1/20,000);
   one correction round for out-of-alphabet graphemes.
6. Per-word `gloss`, `evidence` (dictionary/example/corpus/none), `attested`,
   `count`, `foreign`; `coverage`; `confidence` = evidence share × coverage
   share (support, not correctness); `attested_share`. Falls back to BM25 if
   the embedding server fails (`retrieval_note`).

### Measurements
**Glossary retrieval** (`nabu-translate eval-glossary`, 112 queries derived from
Wiktionary, unreviewed, in `datasets/eval/egy-gloss-queries.jsonl`; reports in
`training-runs/retrieval/`):

| Setting | R@1 | R@5 | R@10 | MRR |
| --- | ---: | ---: | ---: | ---: |
| vector only (Qwen3 512) | 28.6% | 63.4–64.3% | 79.5% | 0.439 |
| exact lookup + vector | 67.0% | 82.1% | 88.4% | 0.739 |
| + Wiktionary glosses joined | 67.9% | 83.0–83.9% | 89.3% | 0.748 (not an independent gain: queries also from Wiktionary) |

**Vector store** (2026-11-21, real index, 200 queries, filtered top 10):
exact NumPy 1.2 ms; Qdrant 1.1 ms p50 / recall 0.978 (separate server);
LanceDB no index 28 ms, IVF_PQ 3.4 ms but recall 0.455 (defaults);
Chroma 53 ms / 0.988; Milvus Lite 1.4 s. pgvector not measured (would need a
PostgreSQL service). Current Go flat search: 12.5 ms (top-10 lexicon filtered),
23.9 ms (top-16 sentences filtered), 45.2 ms (unfiltered); 293 MB heap.
Bench script: `$MODELS_ROOT/apps/nabu-vdb-bench/` (outside repo).
**Decision: use Qdrant behind a small `VectorStore` interface.** The old
in-process flat index remains only for compatibility tests and offline
fixtures; production indexing and serving use Qdrant.

**Embedding model** (2026-11-21, lexicon-only indexes in `datasets/rag-compare/`):
BGE-M3 best for vector-only (R@1 42.0% vs 28.6%, sign test p = 0.024) but no
better with exact lookup (67.0% vs 67.9%; drops four answers from top 10).
Qwen3 1024 ≈ 512. E5-large (unverified community conversion) no better.
Queries are wrapped per model (Qwen3 instruction, E5 `query:`/`passage:`,
BGE-M3 plain) — commit f1ef1f2. **Decision: keep Qwen3-Embedding-0.6B at 512.**
Revisit when vector search carries more load (phrases, sentence retrieval
with its own query set, BGE-M3 sparse as BM25 replacement).
No transliteration-aware Egyptian embedding model exists; transliterations are
matched exactly instead.

### Design not yet built
- **Record schema** (design §3): add `lang`, `translit_orig`, `script`,
  `text` by language, `text_origin` (editor/machine), `lemmas` (sentences now
  carry them in the index, uncommitted), `source_ref`, `license`, `tier`,
  `confidence` (attested/reconstructed/conjectural). `license`, `tier`,
  `source_ref` must travel into API responses.
- **Chunking per kind:** lexicon one entry; sentence one aligned sentence;
  grammar one section with heading path + phenomenon tags; phonology and
  conventions exact-match only, not embedded.
- **Retrieval changes:** (1) lemma-driven examples — built, uncommitted,
  unmeasured; (2) BM25 over the whole corpus — not built; (3) stage as a
  known-value filter (settle AES unknowns with ORAEC metadata + UD stage labels,
  or exclude) — not built. Reranker only after these, kept only if it improves numbers.
- **Grammar:** no openly licensed Middle Egyptian grammar text found; start the
  `grammar` kind from UD treebank constructions with real examples; no prose
  until a licensed source exists.
- **Ingestion to add:** ORAEC text-metadata and UD treebank loaders writing the
  schema; quality report for out-of-alphabet characters and length outliers;
  `translit_orig` for AES/UD/Wiktionary; Go registry generated from
  `sources/registry.yaml` so only `decision: ingest` sources can be fetched.
- **Transliteration normalization** (design §6): one normalizer per language;
  Egyptian target = TLA convention (`ꞽ`, `i̯`, `u̯`, `.` before endings, `=`
  before suffix pronouns). Map BBAW 2018 (done), Tübingen/Schenkel (UD: `ś`,
  `č`, `ṭ`, `č̣`, `ḳ`), Wiktionary (`j`, no separators), Manuel de Codage ASCII.
  `LemmaKey` in `translate/eval_gloss.go` is a lossy eval-only first step.

---

## 6. TTS facts

`tts/train/README.md`: multi-speaker VITS from IPA can be trained from scratch;
pretrained Nabra is authorized and installed. No GPL (espeak-ng banned), Epitran for training labels,
pyminiaudio, MLflow. `tts/symbols.txt` is shared Go/Python, **append-only**,
SHA-256 checked by training, export and runtime. Donor candidates in
`tts/train/configs/donors.yaml` (Common Voice locales whose Epitran maps emit
ʕ ħ χ q: ar, aii, am, ti, ckb, ur, ps, …) — candidates only, not a choice.
`checkpoints/nabra/model.json` points to the pinned Nabra ONNX model in the shared
HF cache. `make tts-pretrained` installs it and `make run-api` prefers it over
`checkpoints/vits/smoke`. Inference stays in Go with direct IPA, including ħ/ʕ;
no Arabic frontend or espeak is used. Apache-2.0 model cards and revision hashes
are recorded in `DATA_LICENSES.md` and `nabu_tts.pretrained`. Egyptian readings
are experimental Arabic donor speech, not validated Egyptian phonetics.

---

## 7. Repository and working-tree state (verify with `git status`)

- Branch `knowledge-system`; `main` is 9 commits behind it; local is **2
  commits ahead of `origin/knowledge-system`** (f1ef1f2, 9f671f7 not pushed).
- Commit history (oldest → newest): web init; go.work.sum; VITS alignment;
  remove old corpus scripts; Egyptian script; translation feature; merged
  corpus + hybrid retrieval + eval + fine-tuning tooling (735b32d); source
  registry (c16d945); exact gloss lookup + per-word evidence (4cb14cd, 09d94c2);
  vector-store comparison + KB design (ecdcf52); Wiktionary/ORAEC join
  (e019985); design status (1139dac); per-model query wrapping (f1ef1f2);
  embedding comparison (9f671f7).
- **Uncommitted:**
  - Lemma-driven sentence retrieval: new `translate/lemma.go`
    (`indexLemmas`, `Translator.lemmaExamples`), `translate/lemma_test.go`
    (`TestLemmaExamples`, `TestHybridLemmaExamples`, `TestLemmaMetadataRebuild`);
    `translate/vector.go` (`Doc.Lemmas` as `aed:<id>`, `CorpusDocs` fills it,
    `resumePoint` uses `reflect.DeepEqual`); `translate/translate.go`
    (`lemmaDocs` field, `fuse(..., extra ...[]ScoredDoc)`); `vector_test.go`;
    `translate/README.md`; `docs/knowledge-base-design.md` status 2026-11-23.
  - `reports/` and `research_notes/` (pronunciation research, Turkish).
  - This file.
- Checked 2026-11-27: `go test ./translate/...` passes (62 s), `go vet` and
  `gofmt` clean on `translate/`.
- **Gotcha:** the live index `datasets/rag/egy/docs.jsonl` was built
  2026-11-16 and has **zero `lemmas` fields**, so lemma retrieval does nothing
  at runtime until `make rag-index` is rerun (needs Ollama +
  `qwen3-embedding:0.6b`). It should take seconds, not an hour: `resumePoint`
  resets on the changed `Doc`s, but `previousVectors` sets the finished index
  aside and reuses vectors for unchanged texts; `TestLemmaMetadataRebuild`
  asserts zero embedding calls on a metadata-only rebuild (passes). Watch the
  "reused" count in the progress line to confirm on the real index.
- Stale local binaries `datasets/rag-compare/nabu-translate{,-new}` (from the
  embedding comparison) — not code, ignore or ask before deleting.
- Old venv issue: a copied `.venv` has stale shebangs ("Failed to spawn:
  pytest"); fix with `rm -rf .venv && make py-train` with `MODELS_ROOT` exported.

---

## 8. Recommended next steps (in order)

1. **Rebuild the index with lemma IDs** (`make rag-index`, after the check in
   §7) and **measure** lemma-driven examples: translation on held-out sentences
   (`make llm-eval`, chrF, with and without the lemma ranking). Keep it only if
   it helps. Then commit (when the user asks).
2. **Close audit step 2 (baselines):** `llm-eval` with `RAG=none` vs full
   retrieval on the held-out split; write numbers into the design doc. Read the
   2026 decontaminated-test-set preprint first and decide the test set.
   Build a sentence-retrieval query set.
3. Remaining cheap retrieval fixes, each measured: BM25 over the whole corpus
   (and drop the keyword LLM call if dense+lemma cover it); settle AES
   unknown-stage sentences (ORAEC metadata, UD stage labels) or exclude them.
4. Schema/ingestion: `translit_orig`, `license`/`tier`/`source_ref` in
   records and API responses; ORAEC-metadata and UD loaders; generate the Go
   registry from `sources/registry.yaml`.
5. Doc drift: README `eval/` description, add Akkadian to languages table,
   `egy-allen` label once replaced; `translate/README.md` "Not done yet" list.
6. Phase 3/4 (pronunciation): implement `egy-egyptological.yaml` with the
   Wiktionary "modern Egyptological" IPA as regression test; then
   `egy-reconstructed-consonants.yaml`; then the lexicon vowel layer. Needs the
   human reading list in §4 for page numbers. TTS: evaluate the installed Nabra
   donor voice before deciding whether additional training is needed.
7. Training (Phase 4/5): only if a measured gap remains. Do not start LoRA
   before baselines exist.

## 9. Questions only the user can answer

- Share-alike for served outputs in a public deployment; committing sign
  `corpus_count` frequencies (`DATA_LICENSES.md` TODOs).
- Contact Nederhof (St Andrews texts), CDLI, TLHdig for license clarification.
- Who reads the Heidelberg/HU Berlin pages blocked to automated access.
- Whether to run `backfill-en` (~1 day; machine English is noisy on the input
  side of training and test sets).
- Keep the audit's phase numbering or the design doc's ("Phase 2" = retrieval).
