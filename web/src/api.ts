// Thin client for nabu-api. In dev, Vite proxies /v1 to the API; for other
// deployments set VITE_API_BASE (e.g. https://api.example.org) at build time.
//
// TODO(wasm): offer an in-browser path that runs the Go g2p package compiled
// with GOOS=js GOARCH=wasm (the package already builds for that target),
// falling back to the HTTP API. Load rule files from g2p/rules at build time.

const BASE = (import.meta.env.VITE_API_BASE as string | undefined) ?? "";

export interface RulesetInfo {
 available?: boolean;
  id: string;
  language: string;
  name: string;
  reference: string;
  version: string;
}

export interface G2PResult {
 complete?: boolean;
 words?: {form: string; status: string; alternatives: {ipa: string; label: string; source_ref: string; license: string}[]}[];
  ipa: string;
  ruleset: string;
  reference: string;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly details?: Record<string, unknown>,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response;
  try {
    const headers = { ...init?.headers } as Record<string, string>;
    if (!(init?.body instanceof FormData)) headers["Content-Type"] = "application/json";
    res = await fetch(BASE + path, {
      ...init,
      headers,
    });
  } catch {
    throw new ApiError(0, "network", "Could not reach the Nabu API. Is it running? (make run-api)");
  }
  const body: unknown = await res.json().catch(() => null);
  if (!res.ok) {
    const err = (body as { error?: { code?: string; message?: string; details?: Record<string, unknown> } } | null)
      ?.error;
    throw new ApiError(res.status, err?.code ?? "http_error", err?.message ?? `HTTP ${res.status}`, err?.details);
  }
  return body as T;
}

export interface GlyphSign {
  glyph: string;
  code?: string;
  description?: string;
  function?: string;
  value?: string;
  /** How the vision model described the sign (image readings). */
  seen?: string;
  /** The model's code and description disagree: the sign is not read. */
  doubtful?: boolean;
}

export interface GlyphWord {
  hieroglyphs: string;
  form?: string;
  /** corpus: attested spelling · sign: sign value only · classifier · unread */
  method: "corpus" | "sign" | "classifier" | "unread";
  count?: number;
  total?: number;
  alternatives?: { form: string; count: number }[];
  lemma?: string;
  gloss?: string;
  signs: GlyphSign[];
}

export interface HieroglyphReading {
  transliteration: string;
  english: string;
  notes?: string;
  /** Model that wrote the English. */
  model: string;
  /** Model that identified the signs of an image. */
  vision_model?: string;
  /** corpus: signs read from the corpus · model: unchecked model reading */
  method: "corpus" | "model";
  hieroglyphs?: string;
  words?: GlyphWord[];
  warnings?: string[];
}

export interface ReaderInfo {
  available: boolean;
  message?: string;
  model?: string;
}

export function reader(): Promise<ReaderInfo> {
  return request<ReaderInfo>("/v1/reader");
}

export function readHieroglyphText(text: string): Promise<HieroglyphReading> {
  return request<HieroglyphReading>("/v1/read", { method: "POST", body: JSON.stringify({ text }) });
}

export function readHieroglyphImage(image: File): Promise<HieroglyphReading> {
  const form = new FormData();
  form.append("image", image);
  return request<HieroglyphReading>("/v1/read-image", { method: "POST", body: form });
}

export async function listRulesets(): Promise<RulesetInfo[]> {
  const body = await request<{ rulesets: RulesetInfo[] }>("/v1/rulesets");
  return body.rulesets;
}

export function toIPA(text: string, ruleset: string): Promise<G2PResult> {
  return request<G2PResult>("/v1/g2p", { method: "POST", body: JSON.stringify({ text, ruleset }) });
}

export interface DataSource {
  id: string;
  name: string;
  url: string;
  license: string;
  attribution?: string;
}

export interface Sign {
  value: string;
  sign: string;
  codepoint: string;
  gardiner?: string;
}

export interface RenderedWord {
  translit: string;
  hieroglyphs: string;
  /** "lexicon": attested spelling from a corpus; "phonetic": spelled sign by sign, not attested. */
  method: "lexicon" | "phonetic";
  attestation?: { hieroglyphs: string; count: number; total: number; variants: number };
  signs?: Sign[];
}

export interface RenderResult {
  input: string;
  hieroglyphs: string;
  words: RenderedWord[];
  sources: DataSource[];
  /** Whether the server has an attested-spelling lexicon loaded. */
  lexicon: boolean;
}

export function render(text: string): Promise<RenderResult> {
  return request<RenderResult>("/v1/render", { method: "POST", body: JSON.stringify({ text }) });
}

export interface VoicesInfo {
  available: boolean;
  message?: string;
  model?: {
    name: string;
    description?: string;
    sample_rate: number;
    languages: string[];
    speakers: string[];
    min_speed: number;
    max_speed: number;
  };
}

export function voices(): Promise<VoicesInfo> {
  return request<VoicesInfo>("/v1/voices");
}

export interface SpeakResult {
  audio: Blob;
  ipa: string;
  ruleset: string;
  rulesetVersion: string;
  reference: string;
  model: string;
  speaker: number;
  /** Empty if some word has no hieroglyph sign; use render() for details. */
  hieroglyphs: string;
}

// The API percent-encodes header values that may contain non-ASCII text.
function header(res: Response, name: string): string {
  const raw = res.headers.get(name) ?? "";
  try {
    return decodeURIComponent(raw);
  } catch {
    return raw;
  }
}

export async function speak(
  text: string,
  ruleset: string,
  opts: { speaker?: number; speed?: number } = {},
): Promise<SpeakResult> {
  let res: Response;
  try {
    res = await fetch(BASE + "/v1/speak", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ text, ruleset, ...opts }),
    });
  } catch {
    throw new ApiError(0, "network", "Could not reach the Nabu API. Is it running? (make run-api)");
  }
  if (!res.ok) {
    const body = (await res.json().catch(() => null)) as {
      error?: { code?: string; message?: string; details?: Record<string, unknown> };
    } | null;
    const err = body?.error;
    throw new ApiError(res.status, err?.code ?? "http_error", err?.message ?? `HTTP ${res.status}`, err?.details);
  }
  return {
    audio: await res.blob(),
    ipa: header(res, "X-Nabu-IPA"),
    ruleset: header(res, "X-Nabu-Ruleset"),
    rulesetVersion: header(res, "X-Nabu-Ruleset-Version"),
    reference: header(res, "X-Nabu-Reference"),
    model: header(res, "X-Nabu-Model"),
    speaker: Number(res.headers.get("X-Nabu-Speaker") ?? 0),
    hieroglyphs: header(res, "X-Nabu-Hieroglyphs"),
  };
}

export interface TranslatorInfo {
  available: boolean;
  message?: string;
  model?: string;
  /** Model names the LLM server advertises (e.g. pulled Ollama models). */
  models?: string[];
}

export function translator(): Promise<TranslatorInfo> {
  return request<TranslatorInfo>("/v1/translator");
}

export interface TranslationExample {
  /** Record ID and source key ("tla", "aes", …); stage when known. */
  id?: string;
  source?: string;
  stage?: string;
  transliteration: string;
  /** The editors' German translation. */
  translation: string;
  date_not_before?: string;
  date_not_after?: string;
  date?: string;
  score: number;
}

/** A dictionary entry given to the model. */
export interface GlossaryEntry {
  id: string;
  source: string;
  lemma: string;
  en?: string;
  /** Where `en` comes from when it is not `source` (e.g. "wiktionary-egy"). */
  en_source?: string;
  de?: string;
  pos?: string;
  score: number;
  /** "exact": `term`, a word of the input, equals one of the entry's glosses; "similar": nearest by meaning. */
  match?: "exact" | "similar";
  term?: string;
  /** How often the lemma occurs in the lemmatized corpus. */
  count?: number;
}

/** One output word with what the dictionary says it means and what backs it. */
export interface TranslatedWord {
  form: string;
  attested: boolean;
  count: number;
  foreign?: string[];
  lemma_id?: string;
  lemma?: string;
  /** Meaning of the lemma the corpus most often analyses this form as. */
  gloss?: string;
  /** Strongest support found: a matched dictionary entry, a retrieved example, the corpus at large, or none. */
  evidence: "dictionary" | "example" | "corpus" | "none";
}

export interface TranslateResult {
  input: string;
  transliteration: string;
  /**
   * Each output word, whether that form occurs in the corpus, and any
   * graphemes the corpus never writes (such words cannot be rendered or converted).
   */
  words: TranslatedWord[];
  /** The model's first answer used graphemes outside the corpus alphabet and was corrected. */
  corrected?: boolean;
  /**
   * Share of output words backed by a retrieved dictionary entry or example, times the share of
   * input content words matched in `coverage`. Support, not accuracy: grammar is not checked.
   */
  confidence: number;
  /** Share of output words that occur anywhere in the corpus. */
  attested_share?: number;
  /** For each content word of the input, the output words the dictionary ties to it. */
  coverage?: { term: string; matched: boolean; words?: string[] }[];
  notes?: string;
  /** German search terms used to retrieve the examples. */
  keywords: string[];
  examples: TranslationExample[];
  /** Dictionary entries found by meaning (only with the vector index). */
  glossary?: GlossaryEntry[];
  /** "hybrid" (keywords + meaning) or "bm25" (keywords only). */
  retrieval?: string;
  retrieval_note?: string;
  model: string;
  sources: DataSource[];
}

export function translate(text: string, lang: string, model?: string): Promise<TranslateResult> {
  return request<TranslateResult>("/v1/translate", {
    method: "POST",
    body: JSON.stringify({ text, lang, ...(model ? { model } : {}) }),
  });
}
