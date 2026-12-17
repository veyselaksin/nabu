import { useEffect, useId, useRef, useState, type DragEvent, type FormEvent, type KeyboardEvent, type RefObject } from "react";
import {
  ApiError,
  listRulesets,
  readHieroglyphImage,
  readHieroglyphText,
  reader,
  render,
  speak,
  toIPA,
  translate,
  translator,
  voices,
  type DataSource,
  type G2PResult,
  type HieroglyphReading,
  type GlyphWord,
  type ReaderInfo,
  type RenderResult,
  type RenderedWord,
  type RulesetInfo,
  type SpeakResult,
  type TranslateResult,
  type TranslatorInfo,
  type VoicesInfo,
} from "./api";
import { LANGUAGES, type Language } from "./languages";
import { CopyButton, Icon, Notice, Spinner, StatusPill, useElapsed, type Status } from "./ui";

// Mirrors the [!IMPORTANT] callout in README.md, plus what is specific to the voice.
const DISCLAIMER = "Egyptological reading is a modern convention, not historical pronunciation. Historical word readings are uncertain reconstructions with source evidence; missing and ambiguous words remain unresolved. Translations are unchecked machine output. Hieroglyph spellings are attested only where marked.";

const DEFAULT_LANGUAGE: Language = LANGUAGES[0]!;

type InputMode = "english" | "transliteration" | "hieroglyphs" | "image";
type Busy = "translate" | "convert" | "speak" | "read" | "read-image" | null;

interface Spoken extends SpeakResult {
  url: string;
}

export function App() {
  const ids = { english: useId(), text: useId(), hieroglyphs: useId(), image: useId(), ruleset: useId(), model: useId() };
  const textRef = useRef<HTMLTextAreaElement>(null);
  const imageRef = useRef<HTMLInputElement>(null);
  const [english, setEnglish] = useState("");
  const [inputMode, setInputMode] = useState<InputMode>("english");
  const [hieroglyphText, setHieroglyphText] = useState("");
  const [imageFile, setImageFile] = useState<File | null>(null);
  const [imagePreview, setImagePreview] = useState("");
  const [reading, setReading] = useState<HieroglyphReading | null>(null);
  const [readerInfo, setReaderInfo] = useState<ReaderInfo | null>(null);
  const [readError, setReadError] = useState<string | null>(null);
  const [translatorInfo, setTranslatorInfo] = useState<TranslatorInfo | null>(null);
  const [translationModel, setTranslationModel] = useState("");
  const [translation, setTranslation] = useState<TranslateResult | null>(null);
  const [translateError, setTranslateError] = useState<string | null>(null);
  const [rulesets, setRulesets] = useState<RulesetInfo[]>([]);
  const [lang, setLang] = useState<Language>(DEFAULT_LANGUAGE);
  const [ruleset, setRuleset] = useState("");
  const [text, setText] = useState(DEFAULT_LANGUAGE.examples[0] ?? "");
  const [result, setResult] = useState<G2PResult | null>(null);
  const [spoken, setSpoken] = useState<Spoken | null>(null);
  const [voice, setVoice] = useState<VoicesInfo | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [glyphs, setGlyphs] = useState<RenderResult | null>(null);
  const [glyphError, setGlyphError] = useState<string | null>(null);
  const [busy, setBusy] = useState<Busy>(null);
  const elapsed = useElapsed(busy === "translate");

  useEffect(() => {
    let cancelled = false;
    listRulesets()
      .then((list) => {
        if (cancelled) return;
        setRulesets(list);
        setRuleset((current) => current || list.find((r) => r.language === DEFAULT_LANGUAGE.code && r.available !== false)?.id || "");
      })
      .catch((e: unknown) => !cancelled && setError(message(e)));
    voices()
      .then((v) => !cancelled && setVoice(v))
      .catch(() => !cancelled && setVoice({ available: false, message: "Could not query /v1/voices." }));
    translator()
      .then((t) => !cancelled && setTranslatorInfo(t))
      .catch(() => !cancelled && setTranslatorInfo({ available: false, message: "Could not query /v1/translator." }));
    reader()
      .then((info) => !cancelled && setReaderInfo(info))
      .catch(() => !cancelled && setReaderInfo({ available: false, message: "Could not query /v1/reader." }));
    return () => {
      cancelled = true;
    };
  }, []);

  // Pick a default model once the server's model list arrives: the configured
  // default if it is listed, otherwise the first advertised model.
  useEffect(() => {
    const models = translatorInfo?.models;
    if (!models || models.length === 0) return;
    setTranslationModel((cur) => {
      if (cur && models.includes(cur)) return cur;
      const def = translatorInfo?.model;
      return def && models.includes(def) ? def : (models[0] ?? "");
    });
  }, [translatorInfo]);

  // Release the previous audio blob whenever a new one replaces it (and on unmount).
  useEffect(() => {
    return () => {
      if (spoken) URL.revokeObjectURL(spoken.url);
    };
  }, [spoken]);

  useEffect(() => {
    if (!imageFile) {
      setImagePreview("");
      return;
    }
    const url = URL.createObjectURL(imageFile);
    setImagePreview(url);
    return () => URL.revokeObjectURL(url);
  }, [imageFile]);

  function chooseImage(file: File | null) {
    setReading(null);
    clearReading();
    if (imageRef.current) imageRef.current.value = "";
    if (file && !IMAGE_TYPES.includes(file.type)) {
      setReadError("Use a JPEG, PNG, or GIF image.");
      return;
    }
    setImageFile(file);
    setReadError(file && file.size > MAX_IMAGE_BYTES ? "Choose an image smaller than 10 MB." : null);
  }

  // In the image tab, an image pasted anywhere on the page is picked.
  useEffect(() => {
    if (inputMode !== "image" || busy !== null) return;
    const onPaste = (e: ClipboardEvent) => {
      const file = Array.from(e.clipboardData?.files ?? []).find((f) => f.type.startsWith("image/"));
      if (file) { e.preventDefault(); chooseImage(file); }
    };
    window.addEventListener("paste", onPaste);
    return () => window.removeEventListener("paste", onPaste);
  });

  const selected = rulesets.find((r) => r.id === ruleset);
  const langRulesets = rulesets.filter((r) => r.language === lang.code);
  const ready = new Set(rulesets.map((r) => r.language));

  function clearReading() {
    setResult(null);
    setGlyphs(null);
    setSpoken(null);
    setError(null);
    setGlyphError(null);
  }

  function editText(next: string) {
    setText(next);
    setTranslation(null);
    clearReading();
  }

  function editEnglish(next: string) {
    setEnglish(next);
    setTranslation(null);
    setTranslateError(null);
    clearReading();
  }

  // Switching language starts over: its own rule set, examples and outputs.
  function chooseLanguage(next: Language) {
    if (next.code === lang.code) return;
    setLang(next);
    setRuleset(rulesets.find((r) => r.language === next.code && r.available !== false)?.id ?? "");
    setText(next.examples[0] ?? "");
    setTranslation(null);
    setTranslateError(null);
    setResult(null);
    setError(null);
    setGlyphs(null);
    setGlyphError(null);
    setSpoken(null);
  }

  // Script rendering is independent of G2P: a word without a sign must not
  // hide the IPA, and vice versa, so its errors are shown separately.
  async function refreshGlyphs(input: string) {
    try {
      setGlyphs(await render(input));
      setGlyphError(null);
    } catch (err) {
      setGlyphs(null);
      setGlyphError(explain(err, selected));
    }
  }

  async function convert(input: string) {
    setBusy("convert");
    clearReading();
    const glyphsDone = refreshGlyphs(input);
    try {
      setResult(await toIPA(input, ruleset));
    } catch (err) {
      setResult(null);
      setError(explain(err, selected));
    } finally {
      await glyphsDone;
      setBusy(null);
    }
  }

  function onConvert(e: FormEvent) {
    e.preventDefault();
    if (canSubmit) void convert(text);
  }

  // A translation replaces the transliteration and is converted right away.
  async function onTranslate(e?: FormEvent) {
    e?.preventDefault();
    if (!canTranslate) return;
    setBusy("translate");
    clearReading();
    setTranslation(null);
    setTranslateError(null);
    let res: TranslateResult;
    try {
      res = await translate(english, lang.code, translationModel || undefined);
    } catch (err) {
      setTranslation(null);
      setTranslateError(message(err));
      setBusy(null);
      return;
    }
    setTranslation(res);
    setText(res.transliteration);
    setSpoken(null);
    if (ruleset !== "") {
      await convert(res.transliteration);
    } else {
      setBusy(null);
    }
  }

  async function onSpeak() {
    setBusy("speak");
    setError(null);
    const glyphsDone = reading ? Promise.resolve() : refreshGlyphs(text);
    try {
      const r = await speak(text, ruleset);
      setSpoken({ ...r, url: URL.createObjectURL(r.audio) });
      setResult((previous) => ({ ...previous, ipa: r.ipa, ruleset: r.ruleset, reference: r.reference }));
    } catch (err) {
      setSpoken(null);
      setError(explain(err, selected));
    } finally {
      await glyphsDone;
      setBusy(null);
    }
  }

  async function onRead(e: FormEvent) {
    e.preventDefault();
    if (!canRead) return;
    setBusy(inputMode === "image" ? "read-image" : "read");
    clearReading();
    setTranslation(null);
    setReading(null);
    setReadError(null);
    try {
      const res = inputMode === "image" ? await readHieroglyphImage(imageFile!) : await readHieroglyphText(hieroglyphText);
      setReading(res);
      // Pronounce the words that were read, so that Listen works here too.
      const words = readWords(res.transliteration);
      if (words && ruleset !== "") {
        setText(words);
        try {
          setResult(await toIPA(words, ruleset));
        } catch (err) {
          setError(explain(err, selected));
        }
      }
    } catch (err) {
      setReadError(message(err));
    } finally {
      setBusy(null);
    }
  }

  // Insert a special sign at the cursor of the transliteration field.
  function insert(sign: string) {
    const el = textRef.current;
    if (!el) return editText(text + sign);
    const { selectionStart: a, selectionEnd: b } = el;
    const next = text.slice(0, a) + sign + text.slice(b);
    editText(next);
    requestAnimationFrame(() => {
      el.focus();
      el.setSelectionRange(a + sign.length, a + sign.length);
    });
  }

  // ⌘/Ctrl + Enter submits a textarea's form.
  function submitOnModEnter(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      e.currentTarget.form?.requestSubmit();
    }
  }

  const canSubmit = busy === null && ruleset !== "" && selected?.available !== false && text.trim() !== "";
  const speakAvailable = voice?.available === true;
  // The smoke-test voice is trained on synthetic tones: it beeps, it does not speak.
  const testVoice = voice?.model?.languages.includes("synthetic") === true;
  const translateAvailable = translatorInfo?.available === true;
  const canTranslate = busy === null && translateAvailable && english.trim() !== "";
  const canRead = busy === null && readerInfo?.available === true && (inputMode === "image" ? imageFile !== null && imageFile.size <= MAX_IMAGE_BYTES : hieroglyphText.trim() !== "");

  const translatorStatus: Status = translatorInfo === null ? "pending" : translateAvailable ? "ok" : "off";
  const voiceStatus: Status = voice === null ? "pending" : speakAvailable ? "ok" : "off";
  const readerStatus: Status = readerInfo === null ? "pending" : readerInfo.available ? "ok" : "off";
  const translatorHint = translateAvailable
    ? `Translation with ${translatorInfo?.model || "the configured model"}`
    : (translatorInfo?.message ?? "Checking whether translation is available…");
  const voiceHint = speakAvailable
    ? `Voice ${voice?.model?.name ?? ""}`.trim()
    : (voice?.message ?? "Checking whether speech synthesis is available…");
  const readerHint = readerInfo?.available ? `Hieroglyph reader ${readerInfo.model ?? "ready"}` : (readerInfo?.message ?? "Checking hieroglyph reader…");

  const isEnglish = inputMode === "english";
  const working = busy === "translate" || busy === "convert" || busy === "read" || busy === "read-image";
  const hasReading = Boolean(result || glyphs);
  const readingName = selected ? modeName(selected) : "Choose a reading mode";

  return (
    <div className="app">
      <div className="backdrop" aria-hidden="true"><span>𓋹 𓂀 𓇳 𓆣 𓊹 𓁹 𓋴 𓅓</span></div>
      <header className="topbar">
        <a className="brand" href="/" aria-label="Nabu home">
          <span className="brand-mark" aria-hidden="true">𓋹</span>
          <span className="brand-name">Nabu<span className="brand-caption">Language studio</span></span>
        </a>
        <div className="pills">
          <StatusPill label="Translation" status={translatorStatus} hint={translatorHint} />
          <StatusPill label="Hieroglyph reader" status={readerStatus} hint={readerHint} />
          <StatusPill label="Voice" status={voiceStatus} hint={voiceHint} />
        </div>
      </header>

      <section className="hero">
        <div>
          <p className="eyebrow"><span /> Ancient languages, rediscovered</p>
          <h1>A little closer to <em>the ancient world.</em></h1>
          <p className="lede">Write a thought. Explore its ancient script. Hear a reconstructed reading.</p>
        </div>
        <div className="hero-seal" aria-hidden="true"><span>𓋹</span><span>𓇳</span><span>𓆣</span></div>
      </section>

      <main>
        <div className="workspace-bar">
          <div className="languages" aria-label="Language">
            {LANGUAGES.map((l) => (
              <button key={l.code} type="button" aria-pressed={l.code === lang.code}
                className={`language${l.code === lang.code ? " language-active" : ""}`}
                disabled={!ready.has(l.code) || busy !== null} onClick={() => chooseLanguage(l)}
                title={ready.has(l.code) ? l.period : `${l.name}: coming soon`}>
                {l.name}<span className="language-meta">{ready.has(l.code) ? "" : "Soon"}</span>
              </button>
            ))}
          </div>
          <span className="workspace-caption">An open window into the past</span>
        </div>

        <div className="studio">
          <section className="composer" aria-labelledby="composer-heading">
            <div className="panel-heading"><span className="section-label" id="composer-heading">01 / Your words</span><span className="small-label">Start here</span></div>
            <div className="mode-switch" role="group" aria-label="Input format">
              {([ ["english", "English"], ["transliteration", "Transliteration"], ["hieroglyphs", "Hieroglyphs"], ["image", "Image"] ] as [InputMode, string][]).map(([mode, label]) =>
                <button key={mode} type="button" aria-pressed={inputMode === mode} disabled={busy !== null} onClick={() => { setInputMode(mode); setReadError(null); }}>{label}</button>)}
            </div>
            <form className="composer-form" onSubmit={isEnglish ? (e) => void onTranslate(e) : inputMode === "transliteration" ? onConvert : onRead}>
              <div className="writing-area">
                <label htmlFor={isEnglish ? ids.english : inputMode === "transliteration" ? ids.text : inputMode === "hieroglyphs" ? ids.hieroglyphs : ids.image} className="visually-hidden">{isEnglish ? "English text" : inputMode === "transliteration" ? "Transliteration" : inputMode === "image" ? "Hieroglyph image" : "Hieroglyph text"}</label>
                {isEnglish ? (
                  <textarea id={ids.english} className="writing-field" value={english} onChange={(e) => editEnglish(e.target.value)}
                    onKeyDown={submitOnModEnter} rows={4} maxLength={2000} disabled={busy !== null}
                    placeholder="What would you like to say?" />
                ) : inputMode === "transliteration" ? (
                  <textarea id={ids.text} ref={textRef} className="writing-field writing-translit" value={text}
                    onChange={(e) => editText(e.target.value)} onKeyDown={submitOnModEnter} rows={4} maxLength={2000}
                    disabled={busy !== null} spellCheck={false} autoCapitalize="off" placeholder="Enter a transliteration…" lang={`${lang.code}-Latn`} />
                ) : inputMode === "hieroglyphs" ? (
                  <textarea id={ids.hieroglyphs} className="writing-field glyph-input" value={hieroglyphText} onChange={(e) => { setHieroglyphText(e.target.value); setReading(null); setReadError(null); clearReading(); }} onKeyDown={submitOnModEnter} rows={4} maxLength={4000} disabled={busy !== null} lang="egy-Egyp" placeholder="Paste or enter hieroglyphs…" />
                ) : (
                  <ImagePicker inputId={ids.image} inputRef={imageRef} file={imageFile} preview={imagePreview} disabled={busy !== null} onPick={chooseImage} />
                )}
                {(inputMode === "english" || inputMode === "transliteration" || inputMode === "hieroglyphs") && <div className="writing-meta"><span>{inputMode === "english" ? "English → " + lang.period : inputMode === "transliteration" ? lang.convention : "Unicode hieroglyphs"}</span><span>{(inputMode === "english" ? english : inputMode === "transliteration" ? text : hieroglyphText).length.toLocaleString()} / {inputMode === "hieroglyphs" ? "4,000" : "2,000"}</span></div>}
              </div>
              {inputMode === "transliteration" && <div className="keys" aria-label="Insert a transliteration sign">
                {lang.keys.map((sign) => <button key={sign} type="button" className="key" disabled={busy !== null}
                  onClick={() => insert(sign)} aria-label={`Insert ${sign}`}>{sign}</button>)}
              </div>}
              {(isEnglish || inputMode === "transliteration") && <div className="suggestions">
                <span className="small-label">Try a phrase</span>
                <div className="chips" aria-label="Example phrases">
                  {(isEnglish ? lang.englishExamples : lang.examples).map((ex) => (
                    <button key={ex} type="button" className={`chip${isEnglish ? "" : " chip-translit"}`} disabled={busy !== null}
                      onClick={() => isEnglish ? editEnglish(ex) : editText(ex)}>{ex}<Icon name="arrow" size={12} /></button>
                  ))}
                </div>
              </div>}

              {inputMode === "image" && <p className="setting-help">The image goes only to the configured vision model ({readerInfo?.model ?? "not configured"}).</p>}
              {inputMode === "hieroglyphs" && <p className="setting-help">Unicode Egyptian hieroglyphs · up to 4,000 characters.</p>}
              {isEnglish && (translatorInfo?.models?.length ?? 0) > 0 && (
                <div className="reading-settings">
                  <label htmlFor={ids.model} className="field-label">Translation model</label>
                  <div className="select-wrap">
                    <select id={ids.model} className="field" value={translationModel} disabled={busy !== null}
                      onChange={(e) => setTranslationModel(e.target.value)}>
                      {translatorInfo!.models!.map((model) => <option key={model} value={model}>{model}</option>)}
                    </select><Icon name="chevron" size={15} />
                  </div>
                </div>
              )}
              {(inputMode === "english" || inputMode === "transliteration") && <div className="reading-settings">
                <label htmlFor={ids.ruleset} className="field-label"><Icon name="book" size={15} /> Reading mode</label>
                <div className="select-wrap">
                  <select id={ids.ruleset} className="field" value={ruleset} disabled={langRulesets.length === 0 || busy !== null}
                    onChange={(e) => { setRuleset(e.target.value); clearReading(); }}>
                    {langRulesets.length === 0 && <option value="">No reading modes available</option>}
                    {langRulesets.map((r) => <option key={r.id} value={r.id} disabled={r.available === false}>{modeName(r)}{r.available === false ? " · unavailable" : ""}</option>)}
                  </select><Icon name="chevron" size={15} />
                </div>
                <p className="setting-help">{ruleset === "egy-historical" ? "Sourced word reconstructions. Some readings may be unresolved." : "A modern scholarly reading convention, not historical speech."}</p>
              </div>}

              <div className="composer-actions">
                <span className="kbd-hint"><kbd>⌘ / Ctrl</kbd><kbd>↵</kbd></span>
                <button type="submit" className="btn btn-primary" disabled={isEnglish ? !canTranslate : inputMode === "transliteration" ? !canSubmit : !canRead}>
                  {working ? <Spinner /> : <Icon name={isEnglish ? "sparkles" : "arrow"} size={17} />}
                  {working ? (busy === "translate" ? `Translating · ${elapsed}s` : busy === "read" || busy === "read-image" ? "Reading hieroglyphs…" : "Preparing reading…") : (isEnglish ? "Translate" : inputMode === "transliteration" ? "Render transliteration" : "Translate to English")}
                </button>
              </div>
              {busy === "translate" && <div className="progress" role="status"><span /><p>Finding words and examples in the corpus. This may take a minute.</p></div>}
              {isEnglish && translatorInfo && !translateAvailable && <Notice kind="info">Translation is currently unavailable. <button className="text-button" type="button" onClick={() => setInputMode("transliteration")}>Use a transliteration instead.</button></Notice>}
              {translateError && <Notice kind="error">{translateError}</Notice>}
              {readError && <Notice kind="error">{readError}</Notice>}
              {(inputMode === "hieroglyphs" || inputMode === "image") && readerInfo && !readerInfo.available && <Notice kind="info">Hieroglyph reading needs a configured vision model. Set NABU_VISION_URL and NABU_VISION_MODEL, then restart the API.</Notice>}
            </form>
          </section>

          <section className="reading" aria-labelledby="reading-heading" aria-busy={working}>
            <div className="panel-heading"><span className="section-label" id="reading-heading">02 / {lang.period}</span><span className="reading-tag">{lang.script}</span></div>
            <div className="reading-content" aria-live="polite">
              {working ? (
                <div className="reading-empty"><span className="empty-emblem working-emblem" aria-hidden="true">𓋹</span><h2>{busy === "translate" ? "Finding the words…" : busy === "read" || busy === "read-image" ? "Reading the inscription…" : "Bringing the script to life…"}</h2><p>{busy === "read" || busy === "read-image" ? "Identifying signs and preparing a cautious English reading." : "Your script and pronunciation will appear together here."}</p><span className="loading-dots" aria-hidden="true">· · ·</span></div>
              ) : (
                <>
                  {reading && <div className="hieroglyph-reading"><div className="output-label"><span className="small-label">English reading · {reading.model}</span>{reading.english && <CopyButton text={reading.english} label="English translation" />}</div><p className="reading-english">{reading.english || <span className="muted">No reliable English reading.</span>}</p><div className="output-label"><span className="small-label">{reading.method === "corpus" ? "Transliteration · from attested corpus spellings" : "Suggested transliteration · unchecked model reading"}</span><CopyButton text={reading.transliteration} label="transliteration" /></div><p className="translit reading-translit-output" lang="egy-Latn">{reading.transliteration}</p>{reading.words && reading.words.length > 0 && <ReadingWords words={reading.words} image={Boolean(reading.vision_model)} />}{reading.notes && <p className="reference">{reading.notes}</p>}{reading.warnings && reading.warnings.length > 0 && <Notice kind="warn">{reading.warnings.length === 1 ? reading.warnings[0] : <><strong className="notice-title">Check before you rely on this reading</strong><ul className="notice-list">{reading.warnings.map((w, i) => <li key={i}>{w}</li>)}</ul></>}</Notice>}{reading.method === "model" && <Notice kind="warn">Machine vision can misidentify signs. This is a tentative reading; check it against the original inscription and specialist sources.</Notice>}<button type="button" className="btn btn-secondary" disabled={!readWords(reading.transliteration)} onClick={() => { setText(readWords(reading.transliteration)); setInputMode("transliteration"); setReading(null); }}>Explore pronunciation <Icon name="arrow" size={14} /></button></div>}
                  {readError && <Notice kind="error">{readError}</Notice>}
                  {glyphError && <Notice kind="error">{glyphError}</Notice>}
                  {glyphs && !glyphError && <><div className="output-label"><span className="small-label">Written in {lang.script.toLowerCase()}</span><CopyButton text={glyphs.hieroglyphs} label={lang.script.toLowerCase()} /></div><Hieroglyphs result={glyphs} /></>}
                  {!reading && !hasReading && !glyphError && !error && !readError && <div className="reading-empty">
                    <span className="empty-emblem" aria-hidden="true">𓋹</span><h2>{inputMode === "image" || inputMode === "hieroglyphs" ? "Read an ancient inscription." : "A new life for ancient words."}</h2><p>{inputMode === "image" || inputMode === "hieroglyphs" ? "The reader will suggest a transliteration and English meaning." : isEnglish ? "Enter a phrase or choose an example to explore its script and sound." : "Render your transliteration to explore its script and pronunciation."}</p>
                    <span className="empty-path">Words <span>→</span> Script <span>→</span> Sound</span>
                  </div>}
                  {hasReading && !reading && <div className="transliteration-result"><div><span className="small-label">Transliteration</span><p lang={`${lang.code}-Latn`}>{text}</p></div><button type="button" className="text-button" disabled={busy !== null} onClick={() => { setInputMode("transliteration"); requestAnimationFrame(() => textRef.current?.focus()); }}>Edit<Icon name="arrow" size={13} /></button></div>}
                  {error && <Notice kind="error">{error}</Notice>}
                </>
              )}
            </div>

            <div className="pronunciation-section">
              <div className="pronunciation-heading"><div><h2><Icon name="wave" size={17} /> Pronunciation</h2><p>{readingName}</p></div>
                <button type="button" className="btn btn-listen" onClick={() => void onSpeak()}
                  disabled={!canSubmit || !speakAvailable || !result || result.complete === false} title={voiceHint}>
                  {busy === "speak" ? <Spinner /> : <Icon name="play" size={15} />}{busy === "speak" ? "Preparing…" : "Listen"}
                </button>
              </div>
              <div aria-live="polite">
                {result && !error && !working ? <div className="ipa-line"><output className="ipa">{result.complete === false ? "Incomplete reading" : result.ipa === "" ? "∅" : `/${displayIPA(result.ipa)}/`}</output>{result.complete !== false && <CopyButton text={result.ipa} label="IPA" />}</div> : <p className="pronunciation-placeholder">{working ? "Preparing your reading…" : "Your pronunciation will appear here."}</p>}
                {result?.complete === false && <Notice kind="warn">Some words have no unique sourced reading. Review the word details below; audio is unavailable for this result.</Notice>}
                {spoken && !error && <figure className="player"><audio controls autoPlay src={spoken.url}>Your browser cannot play WAV audio.</audio><figcaption>{testVoice ? "Synthetic test tones" : "Synthetic reading"} · {spoken.model}<a href={spoken.url} download="nabu-reading.wav" className="text-button">Download WAV</a></figcaption></figure>}
              </div>
              {voice && !speakAvailable && <p className="reference">Audio is currently unavailable. You can still explore the written pronunciation.</p>}
              {testVoice && <Notice kind="warn">This test voice produces synthetic tones, not speech.</Notice>}
            </div>
          </section>
        </div>

        <div className="workspace-note"><Icon name="info" size={15} /><p>A reconstruction, not a recording. Translations are machine-generated; historical readings remain uncertain.</p></div>
        {translation && <details className="evidence-panel"><summary><span><Icon name="book" size={18} /><strong>Behind the translation</strong><span className="muted">Vocabulary, examples & sources</span></span><Icon name="chevron" size={18} /></summary><Translation result={translation} /></details>}
        {selected && <details className="evidence-panel"><summary><span><Icon name="wave" size={18} /><strong>About this reading</strong><span className="muted">Convention & pronunciation evidence</span></span><Icon name="chevron" size={18} /></summary>
          <div className="evidence-body"><p className="reference">{selected.name} · v{selected.version}</p><p>{selected.reference}</p>
            {voice?.model?.description && <p className="reference">{voice.model.description}</p>}
            {result?.words && <div className="word-readings">{result.words.map((w, i) => <div className="word-reading" key={i}><div className="word-reading-head"><strong lang={`${lang.code}-Latn`}>{w.form}</strong><span className={`word-status status-${w.status}`}>{w.status}</span></div>
              {w.alternatives.map((a,j) => <div className="reading-alternative" key={j}><span className="translit-sm">/{displayIPA(a.ipa)}/</span><span>{a.label}</span><span className="reference">{a.source_ref.startsWith("https://") ? <a href={a.source_ref} target="_blank" rel="noreferrer">Source ↗</a> : a.source_ref} · {a.license}</span></div>)}
            </div>)}</div>}
          </div>
        </details>}
      </main>
      <footer className="footer"><span><strong>Nabu</strong> · An open exploration of ancient languages</span><details><summary>How to read these results<Icon name="chevron" size={14} /></summary><p>{DISCLAIMER}</p></details></footer>
    </div>
  );
}


// The tie bar U+0361 (t͡ʃ, d͡ʒ) is missing from every web font subset we ship,
// so browsers draw it as boxes. Display drops it ("tʃ" is also standard IPA);
// copy and speech keep the exact string.


const IMAGE_TYPES = ["image/jpeg", "image/png", "image/gif"];
const MAX_IMAGE_BYTES = 10 * 1024 * 1024;

function formatBytes(n: number) {
  return n < 1024 * 1024 ? `${Math.max(1, Math.round(n / 1024))} KB` : `${(n / 1024 / 1024).toFixed(1)} MB`;
}

// Drop zone and preview for the image to read. The native file input stays
// in the DOM (hidden) so the label, keyboard and screen readers still work.
function ImagePicker({ inputId, inputRef, file, preview, disabled, onPick }: {
  inputId: string;
  inputRef: RefObject<HTMLInputElement | null>;
  file: File | null;
  preview: string;
  disabled: boolean;
  onPick: (file: File | null) => void;
}) {
  const [dragging, setDragging] = useState(false);
  const [size, setSize] = useState<{ w: number; h: number } | null>(null);
  const open = () => inputRef.current?.click();
  const drop = (e: DragEvent) => {
    e.preventDefault();
    setDragging(false);
    if (!disabled) onPick(e.dataTransfer.files?.[0] ?? null);
  };
  const dragProps = {
    onDragOver: (e: DragEvent) => { e.preventDefault(); if (!disabled) setDragging(true); },
    onDragLeave: () => setDragging(false),
    onDrop: drop,
  };
  const input = <input ref={inputRef} id={inputId} className="visually-hidden" type="file" accept={IMAGE_TYPES.join(",")} disabled={disabled}
    onChange={(e) => onPick(e.target.files?.[0] ?? null)} />;

  if (!file) {
    return (
      <label htmlFor={inputId} className={`image-drop${dragging ? " image-drop-active" : ""}${disabled ? " image-drop-disabled" : ""}`} {...dragProps}>
        {input}
        <span className="image-drop-icon" aria-hidden="true"><Icon name="image" size={26} /></span>
        <span className="image-drop-title">{dragging ? "Drop the image here" : "Drop a photo of an inscription"}</span>
        <span className="image-drop-hint">or paste it, or</span>
        <span className="btn btn-secondary image-drop-button">Choose image</span>
        <span className="image-drop-formats">JPEG, PNG or GIF · up to 10 MB · one line of clear signs reads best</span>
      </label>
    );
  }
  return (
    <div className={`image-card${dragging ? " image-drop-active" : ""}`} {...dragProps}>
      {input}
      <div className="image-card-frame">
        {preview && <img src={preview} alt="Selected inscription" onLoad={(e) => setSize({ w: e.currentTarget.naturalWidth, h: e.currentTarget.naturalHeight })} />}
      </div>
      <div className="image-card-bar">
        <div className="image-card-meta">
          <span className="image-card-name" title={file.name}>{file.name}</span>
          <span className="image-card-details">{formatBytes(file.size)}{size ? ` · ${size.w} × ${size.h}` : ""}</span>
        </div>
        <div className="image-card-actions">
          <button type="button" className="btn btn-secondary btn-small" disabled={disabled} onClick={open}><Icon name="image" size={14} />Replace</button>
          <button type="button" className="icon-button" disabled={disabled} onClick={() => { setSize(null); onPick(null); }} aria-label="Remove image" title="Remove image"><Icon name="close" size={16} /></button>
        </div>
      </div>
    </div>
  );
}

// The words that were read: unread signs ("?") cannot be pronounced.
const readWords = (translit: string) => translit.split(/\s+/).filter((w) => w && w !== "?").join(" ");

const METHOD_LABEL: Record<GlyphWord["method"], string> = {
  corpus: "attested",
  sign: "sign value only",
  classifier: "classifier · not read",
  unread: "unread",
};

// Dictionary entries list many senses; the first two say what a word means.
const shortGloss = (g: string) => { const senses = g.split(";").map((x) => x.trim()).filter(Boolean); return senses.slice(0, 2).join("; ") + (senses.length > 2 ? "; …" : ""); };

// One row per word: the signs (with code and description, and for images
// what the vision model said it saw), the reading and its corpus evidence.
function ReadingWords({ words, image }: { words: GlyphWord[]; image: boolean }) {
  return (
    <ol className="reading-words">
      {words.map((w, i) => (
        <li key={i} className={`reading-word reading-word-${w.method}`}>
          <span className="glyphs reading-word-glyphs" lang="egy-Egyp">{w.hieroglyphs}</span>
          <div className="reading-word-body">
            <div><span className="translit" lang="egy-Latn">{w.form || "?"}</span> <span className="reading-word-method">{w.signs.length > 0 && w.signs.every((s) => s.doubtful) ? "uncertain sign · not read" : METHOD_LABEL[w.method]}{w.method === "corpus" && w.total ? ` · ${w.count} of ${w.total} occurrences` : ""}</span></div>
            {w.gloss && <div className="reading-word-gloss" title={w.gloss}>{shortGloss(w.gloss)}</div>}
            {w.alternatives && w.alternatives.length > 0 && <div className="reference">Also read: {w.alternatives.map((a) => `${a.form} (${a.count})`).join(", ")}</div>}
            <div className="reference">{w.signs.map((s) => [s.code, s.description].filter(Boolean).join(" ") + (image && s.seen ? ` (model saw: “${s.seen}”)` : "")).join(" · ")}</div>
          </div>
        </li>
      ))}
    </ol>
  );
}

const displayIPA = (ipa: string) => ipa.replaceAll("\u0361", "");

function modeName(ruleset: RulesetInfo): string {
  if (ruleset.id === "egy-egyptological") return "Egyptological convention";
  if (ruleset.id === "egy-historical") return "Historical reconstruction";
  return ruleset.name;
}

function Translation({ result }: { result: TranslateResult }) {
  const attested = result.words.filter((w) => w.attested).length;
  const foreign = result.words.filter((w) => (w.foreign?.length ?? 0) > 0);
  const share = result.words.length ? attested / result.words.length : 0;
  const unmatched = (result.coverage ?? []).filter((c) => !c.matched).map((c) => c.term);
  const evidenceLabel: Record<string, string> = {
    dictionary: "dictionary entry for a word of your text",
    example: "occurs in a retrieved example",
    corpus: "occurs in the corpus, not in what was retrieved",
    none: "no support found",
  };
  return (
    <div className="translation">
      <div className="translation-head">
        <p className="translit" lang="egy-Latn">
          {result.words.map((w, i) => {
            const kind = w.foreign?.length ? "foreign" : w.attested ? "attested" : "unattested";
            const title = w.foreign?.length
              ? `${w.form}: uses ${w.foreign.map((g) => `“${g}”`).join(", ")}, which the corpus never writes`
              : w.attested
                ? `${w.form}: ${w.count}× in the corpus`
                : `${w.form}: not found in the corpus`;
            return (
              <span key={i} className={`word word-${kind}`} title={title}>
                {w.form}
                {w.attested && <sup>{w.count}</sup>}
              </span>
            );
          })}
        </p>
        <CopyButton text={result.transliteration} label="transliteration" />
      </div>

      <div className="meter" aria-label={`Vocabulary check: ${attested} of ${result.words.length} words occur in the corpus`}>
        <div className="meter-bar">
          <span style={{ width: `${Math.round(share * 100)}%` }} />
        </div>
        <span className="meter-label">
          <strong>
            {attested}/{result.words.length}
          </strong>{" "}
          words attested in the corpus
        </span>
      </div>
      <ul className="glossary" aria-label="What each output word means according to the dictionary">
        {result.words.map((w, i) => (
          <li key={i}>
            <span className="translit-sm" lang="egy-Latn">
              {w.form}
            </span>
            <span>{w.gloss || <span className="muted">not in the lemmatized corpus</span>}</span>
            <span className="provenance">{evidenceLabel[w.evidence] ?? w.evidence}</span>
          </li>
        ))}
      </ul>
      {unmatched.length > 0 && (
        <p className="muted" role="note">
          No output word could be tied through the dictionary to: <strong>{unmatched.join(", ")}</strong>. These may be
          missing or mistranslated.
        </p>
      )}
      <p className="muted">
        Support score {Math.round(result.confidence * 100)}%: how well the chosen words are backed by retrieved
        evidence and cover your text. It does not check grammar or word order.
      </p>
      <ul className="legend">
        <li>
          <span className="swatch swatch-attested" /> attested
        </li>
        <li>
          <span className="swatch swatch-unattested" /> not found, possibly invented
        </li>
        {foreign.length > 0 && (
          <li>
            <span className="swatch swatch-foreign" /> not valid transliteration
          </li>
        )}
      </ul>
      <p className="reference">This checks vocabulary only, not grammar or meaning.</p>

      {foreign.length > 0 && (
        <Notice kind="warn">
          {foreign.map((w) => w.form).join(", ")} {foreign.length === 1 ? "uses" : "use"} letters the TLA never writes, so{" "}
          {foreign.length === 1 ? "it" : "they"} cannot be written in the original script or pronounced. Use Edit to update the transliteration (for example yod is “ꞽ”).
        </Notice>
      )}
      {result.corrected && (
        <p className="reference">
          The model’s first answer used letters outside the TLA alphabet; it was asked to correct them.
        </p>
      )}
      {result.notes && (
        <blockquote className="model-note">
          <span>Model note</span>
          {result.notes}
        </blockquote>
      )}

      <details className="examples">
        <summary>
          <Icon name="chevron" size={14} />
          {result.examples.length} example sentence{result.examples.length === 1 ? "" : "s"} given to the model
          {result.keywords.length > 0 && (
            <span className="keywords">
              {result.keywords.map((k) => (
                <span key={k} lang="de">
                  {k}
                </span>
              ))}
            </span>
          )}
        </summary>
        <ol>
          {result.examples.map((ex, i) => (
            <li key={i}>
              <span className="translit-sm" lang="egy-Latn">
                {ex.transliteration}
              </span>
              <span className="muted" lang="de">
                {ex.translation}
              </span>
              {ex.source && (
                <span className="provenance">
                  {ex.id ?? ex.source}
                  {ex.date ? ` · ${ex.date}` : ""}
                </span>
              )}
            </li>
          ))}
        </ol>
        <p className="reference">
          {result.retrieval === "hybrid"
            ? "Found by meaning (embeddings) and by German keywords. "
            : "Found by German keywords. "}
          The corpus translations are German, as published by the editors.
          {result.retrieval_note && ` Vector search was not used: ${result.retrieval_note}.`}
        </p>
      </details>
      {result.glossary && result.glossary.length > 0 && (
        <details className="examples">
          <summary>
            <Icon name="chevron" size={14} />
            {result.glossary.length} dictionary entr{result.glossary.length === 1 ? "y" : "ies"} given to the model
          </summary>
          <ul className="glossary">
            {result.glossary.map((g) => (
              <li key={g.id}>
                <span className="translit-sm" lang="egy-Latn">
                  {g.lemma}
                </span>
                <span>
                  {g.en || <span className="muted" lang="de">{g.de}</span>}
                  {g.en_source && <span className="muted"> (English: {g.en_source})</span>}
                </span>
                <span className="provenance">
                  {g.id}
                  {g.pos ? ` · ${g.pos}` : ""}
                </span>
              </li>
            ))}
          </ul>
        </details>
      )}
      <Sources sources={result.sources} prefix={`Model: ${result.model}. Examples and vocabulary`} />
    </div>
  );
}

function Hieroglyphs({ result }: { result: RenderResult }) {
  const phonetic = result.words.some((w) => w.method === "phonetic" && w.hieroglyphs !== "");
  const attested = result.words.some((w) => w.method === "lexicon");
  return (
    <>
      <div className="glyph-panel">
        <p className="glyphs" lang="egy-Egyp">
          {result.words
            .filter((w) => w.hieroglyphs !== "")
            .map((w, i) => (
              <span key={i} className={`glyph-word ${w.method}`} title={wordTitle(w)}>
                <span className="glyph">{w.hieroglyphs}</span>
                <span className="glyph-translit" lang="egy-Latn">
                  {w.translit}
                </span>
              </span>
            ))}
        </p>
      </div>
      {(phonetic || attested) && (
        <ul className="legend legend-stack">
          {attested && (
            <li>
              <span className="swatch swatch-attested" /> Attested spelling: the most frequent spelling of this word form
              in the corpus.
            </li>
          )}
          {phonetic && (
            <li>
              <span className="swatch swatch-unattested" /> Spelled sign by sign from one-consonant signs
              {result.lexicon ? " (word not found in the corpus)" : ""}. Not an attested spelling: scribes combined
              multi-consonant signs, phonetic complements and classifiers.
            </li>
          )}
        </ul>
      )}
      <Sources sources={result.sources} prefix="Data" />
    </>
  );
}

function Sources({ sources, prefix }: { sources: DataSource[]; prefix: string }) {
  if (sources.length === 0) return null;
  return (
    <details className="sources">
      <summary>
        <Icon name="book" size={14} /> Sources and license
      </summary>
      {sources.map((s) => (
        <p key={s.id} className="reference">
          {prefix}: <a href={s.url}>{s.name}</a> ({s.license}){s.attribution ? `. ${s.attribution}` : ""}
        </p>
      ))}
    </details>
  );
}

function wordTitle(w: RenderedWord): string {
  if (w.method === "lexicon" && w.attestation) {
    const a = w.attestation;
    return `${w.translit}: attested ${a.count} of ${a.total} times in this spelling (${a.variants} spelling${a.variants === 1 ? "" : "s"} in the corpus)`;
  }
  const signs = (w.signs ?? []).map((s) => `${s.value} = ${s.gardiner || s.codepoint}`).join(", ");
  return `${w.translit}: phonetic spelling, not attested (${signs})`;
}

// Readable messages for the errors a user can fix or should understand; the
// API's own message stays available on hover.
function explain(e: unknown, rs: RulesetInfo | undefined): string {
  if (e instanceof ApiError) {
    const g = typeof e.details?.grapheme === "string" ? e.details.grapheme : "";
    const word = typeof e.details?.word === "string" ? e.details.word : "";
    if (e.code === "unknown_grapheme" && g) {
      const placeholder = rs?.version.includes("placeholder")
        ? " This rule set is still a placeholder that covers only a few signs; the full rules from its reference are not in yet."
        : "";
      return `“${g}” is not covered by the ${rs?.id ?? "selected"} reconstruction.${placeholder}`;
    }
    if (e.code === "no_sign" && g) {
      return `No hieroglyph is defined for “${g}”${word ? ` in “${word}”` : ""}, and the word is not in the corpus lexicon.`;
    }
  }
  return message(e);
}

function message(e: unknown): string {
  if (e instanceof ApiError) return e.message;
  return e instanceof Error ? e.message : String(e);
}
