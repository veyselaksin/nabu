<div align="center">

<img src="docs/assets/nabu-icon.png" alt="Nabu logo" width="140">

# Nabu

**Translate English into extinct ancient languages and hear a reconstructed pronunciation.**

Nabu is an open pipeline that takes English text, translates it into an ancient language,
renders it in its original script, converts it to IPA using a published scholarly
reconstruction, and synthesizes speech. Every stage can be used on its own.

[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
![Status: early development](https://img.shields.io/badge/status-early%20development-orange.svg)

</div>

> [!IMPORTANT]
> **Nobody knows exactly how these languages sounded.** There are no recordings of
> Middle Egyptian, Sumerian or Hittite. Everything Nabu speaks is based on a
> **named pronunciation convention or sourced word reconstruction**, and every output is labeled with the
> reconstruction it follows (for example `egy-egyptological`). Other scholars reconstruct
> these languages differently.
>
> Translations of modern concepts (computers, airplanes, democracy) are
> **approximations**. The ancient languages had no words for them.
>
> Nabu is an **educational and research tool, not ground truth**. Treat its output
> as one informed hypothesis, not as the way these languages were actually spoken.

## What it does

```
English text
    │
    ▼
┌───────────────────────────────┐
│ 1. Translation                │  LLM + RAG (LoRA planned)
└───────────────────────────────┘
    │  transliteration + confidence score
    ▼
┌───────────────────────────────┐
│ 2. Script rendering           │  corpus lexicon + sign list
└───────────────────────────────┘
    │  Unicode hieroglyphs / cuneiform
    ▼
┌───────────────────────────────┐
│ 3. Pronunciation (G2P)        │  rule engine, one YAML file per reconstruction
└───────────────────────────────┘
    │  IPA
    ▼
┌───────────────────────────────┐
│ 4. Speech (TTS)               │  IPA-input VITS model
└───────────────────────────────┘
    │
    ▼
  .wav
```

1. **Translation**: a local LLM, grounded with example sentences retrieved from
   the TLA corpus (RAG), produces a transliteration. Each output word is checked
   against the corpus, and the share found there is the confidence score.
   LoRA fine-tuning is planned. See [translate/README.md](translate/README.md).
2. **Script rendering**: each word gets its most frequent attested spelling from
   a corpus lexicon (TLA). Words the lexicon doesn't have are spelled sign by
   sign from the Unicode sign list and labeled as unattested. Scribes didn't
   write that way.
3. **Pronunciation**: a sourced Egyptological reading convention supplies IPA;
   a separate historical mode returns documented Middle Egyptian word readings
   where available. See [pronunciation and coverage](docs/pronunciation.md).
4. **Speech**: a VITS model that takes IPA as input synthesizes a `.wav` file.

Hieroglyph reading is an experimental path: `./start.sh` starts local Ollama
with `qwen2.5vl:3b` by default (about 3.2 GB, downloaded on first run). You can
override `NABU_VISION_URL` and `NABU_VISION_MODEL` for another OpenAI-compatible
multimodal model. The reader proposes an Egyptological transliteration and
English translation from a JPEG/PNG/GIF image or copied Unicode hieroglyphs. It reports notes
for uncertain signs. Its output is unchecked machine interpretation; it does
not identify a proven reading or replace expert review. Image bytes go only to
the configured vision endpoint.

Each stage is independent. For example, you can feed a real transliteration from a
published text straight into G2P and TTS, skipping translation entirely.

## Languages

| Language       | Code  | Script                | Reconstruction | Status         |
| -------------- | ----- | --------------------- | -------------- | -------------- |
| Middle Egyptian | `egy` | Egyptian hieroglyphs | `egy-egyptological`    | 🚧 In progress |
| Sumerian       | `sux` | Cuneiform             | TBD            | 📋 Planned     |
| Hittite        | `hit` | Cuneiform             | TBD            | 📋 Planned     |

## Fully open

Every component uses an OSI-approved license that permits commercial use.
There are **no non-commercial (NC) models or weights** anywhere in the project.

| Component           | Choice                                          | License        |
| ------------------- | ----------------------------------------------- | -------------- |
| Code                | Nabu                                            | Apache-2.0     |
| Base LLM            | Qwen3 family (Apache-2.0 checkpoints only; default `qwen3:4b-instruct`) | Apache-2.0 |
| Embeddings          | Qwen3-Embedding                                 | Apache-2.0     |
| LLM inference       | Ollama or llama.cpp (any OpenAI-compatible server) | MIT         |
| TTS inference       | ONNX Runtime via onnxruntime_go                 | MIT            |
| Vector store        | Qdrant collection with payload-backed corpus documents | Apache-2.0 |
| HTTP router         | chi                                             | MIT            |
| Training            | PyTorch, PEFT, TRL                              | BSD-3, Apache-2.0, Apache-2.0 |
| TTS model code      | VITS, adapted from jaywalnut310/vits            | MIT            |
| TTS training labels | Epitran (orthography → IPA; no espeak-ng)       | MIT            |
| Experiment tracking | MLflow (`mlflow-skinny`)                        | Apache-2.0     |
| TTS training audio  | Mozilla Common Voice                            | CC0            |
| Web demo            | React, Vite, TypeScript                         | MIT, MIT, Apache-2.0 |
| Fonts               | Noto Sans Egyptian Hieroglyphs, Noto Sans Cuneiform | OFL-1.1    |
| Hieroglyph sign data | Unicode Unikemet database                      | Unicode-3.0    |

**About text corpora.** The scholarly corpora Nabu learns from (ORACC, CDLI, TLA)
carry their own licenses, and some are share-alike. To respect those terms, Nabu
does **not** redistribute corpus data. Instead it ships tools in [`data/`](data/)
that download and clean the data on your machine. See
[DATA_LICENSES.md](DATA_LICENSES.md) for the terms of each source.

## Why Go?

Everything that runs is Go: the G2P engine, the HTTP API, data tools, evaluation,
and inference (a local OpenAI-compatible server such as Ollama or llama.cpp for the
LLM, onnxruntime_go for TTS). There is no Python at
request time, and the G2P engine also compiles to
WASM for the browser demo.

Python is confined to `translate/train/` and `tts/train/`, because the model
training ecosystem lives there.

## Repository layout

```
nabu/
├── g2p/                 Go rule engine + CLI (nabu-g2p) + rules/*.yaml
├── script/              Go hieroglyph renderer + CLI (nabu-script) + signs/ (embedded sign list)
├── api/                 Go HTTP service
├── data/                Go download/build tools (nabu-data; no corpus data committed)
├── translate/           Go translation: TLA retrieval + LLM client + CLI (nabu-translate)
├── eval/                Go metrics + held-out test sets
├── translate/train/     Python LoRA fine-tuning (planned)
├── tts/                 Go TTS runtime (ONNX Runtime) + CLI (nabu-tts) + symbols.txt
├── tts/train/           Python VITS training + ONNX export
└── web/                 React demo
```

## Quick start

> [!WARNING]
> Nabu is in early development. Interfaces, rule files and output formats will
> change without notice. G2P and hieroglyph rendering work. Translation runs
> with a general-purpose local model and is unchecked machine output. The speech
> pipeline supports a pretrained Arabic donor voice. Egyptian pronunciation
> with that voice is experimental and has not been validated by an Egyptologist.

Requires Go.

```sh
git clone https://github.com/<your-username>/nabu
cd nabu

# Transliteration → IPA, using the conventional Egyptological reading
go run ./g2p/cmd/nabu-g2p --rules g2p/rules/egy-egyptological.yaml "ꜥnḫ"

# Transliteration → hieroglyphs (sign by sign; * marks unattested spellings)
go run ./script/cmd/nabu-script "ꜥnḫ"

# Attested spellings: download TLA (CC BY-SA 4.0) and build a local lexicon
make lexicon
go run ./script/cmd/nabu-script --lexicon "$(make -s paths | sed -n 's/^NABU_DATA_DIR=//p')/tla/lexicon-egy.tsv" "ꜥnḫ"
```

The whole stack (Ollama, Qdrant when a vector index exists, API, web demo) with one command. It downloads what is
missing first (TLA corpus, ONNX Runtime, the ~2.5 GB language model, and the
~3.2 GB vision model), prefixes
each service's output like `docker compose`, and Ctrl-C stops everything.
Needs Go, Node.js and [Ollama](https://ollama.com); set `MODELS_ROOT` in `.env`
to keep the heavy files on another drive (see [.env.example](.env.example)):

Semantic retrieval also needs Docker Desktop running. The launcher starts local
Qdrant through Docker Compose and waits for readiness before starting the API.
An already available Qdrant server is reused and left running on exit; a custom
remote `NABU_VECTOR_URL` must be started separately.

```sh
./start.sh                  # → http://localhost:5173
./start.sh --no-llm         # skip text translation; keep the local image reader
```

Or step by step. English → transliteration (needs [Ollama](https://ollama.com), MIT, and the TLA corpus):

```sh
make run-llm                # in another terminal: ollama serve
make llm-pull data-fetch    # qwen3:4b-instruct (~2.5 GB, Apache-2.0) + TLA
make run-api                # translation is enabled when the corpus exists
curl -X POST localhost:8080/v1/translate -d '{"text":"may the king live"}'
```

Semantic retrieval uses Qdrant for embeddings and document payloads. Start it
with `docker compose up qdrant`, then build or refresh the collection with:

```sh
make rag-index
```

The collection defaults to `nabu_egy` at `http://127.0.0.1:6333`; configure
`NABU_VECTOR_URL`, `NABU_VECTOR_COLLECTION`, and `NABU_VECTOR_API_KEY` for a
remote deployment. `NABU_RAG_INDEX` contains only the build manifest used to
validate the embedding model and dimensions.

Speech (also needs [uv](https://docs.astral.sh/uv/) and a C compiler for cgo):

```sh
export MODELS_ROOT='/Volumes/1TB SSD/OpenSourceModels' # your mounted model drive
make py-train tts-pretrained ort
make run-api                # automatically selects the installed Nabra voice
curl -X POST localhost:8080/v1/speak -d '{"text":"ꜥnḫ","ruleset":"egy-egyptological"}' -o out.wav
```

The pinned Apache-2.0 Nabra model is about 326 MB; weights and voice data stay
on the model drive. Runtime inference is local Go/ONNX with direct IPA input.
`make tts-smoke` still builds a synthetic-tone pipeline test, not a speech voice.
An explicit `NABU_TTS_MODEL` or `make run-api MODEL=...` overrides voice selection.

See [tts/train/README.md](tts/train/README.md) for real training data and GPU training,
and [CONTRIBUTING.md](CONTRIBUTING.md#3-no-corpus-data-audio-or-model-weights-in-git) for
where datasets, checkpoints and training runs are stored.

## How we validate

Since there is no audio to compare against, validation checks each stage against
what *can* be checked.

- **Translation**: chrF score on held-out expert translations. Each output word is
  also checked against a dictionary; unknown words lower the confidence score.
- **Pronunciation rules**: unit tests against transliteration → IPA pairs taken from
  the cited reconstruction.
- **Speech**: a phoneme recognizer transcribes the generated audio, and the phoneme
  error rate is measured against the input IPA. This checks that the model says what
  it was asked to say, not that the reconstruction is correct.
- **Expert review**: the real gold standard. If you are an Egyptologist,
  Assyriologist or Hittitologist, your review is the most valuable contribution
  this project can receive. Please open an issue.

## Contributing

- **Philologists**: pronunciation rules are plain YAML in
  [`g2p/rules/`](g2p/rules/). You can edit them without writing code. Please cite
  your sources in the pull request.
- **Reviewers**: if you spot a wrong translation, sign or pronunciation, open an
  issue. Citations help, but are not required to report a problem.
- **Engineers**: look for issues labeled `good first issue`.

See [CONTRIBUTING.md](CONTRIBUTING.md) for details.

## Why "Nabu"?

Nabu was the Mesopotamian god of scribes, writing and wisdom. His symbol was the
stylus used to press wedges into clay.

## License

Code is licensed under [Apache-2.0](LICENSE). Model weights follow whatever license
their training data requires; each model card states it.
