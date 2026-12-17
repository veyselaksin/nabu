package translate

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Methods of a HieroglyphReading.
const (
	// ReadingCorpus: the transliteration comes from the corpus and sign
	// data (GlyphReader); a model only words the English.
	ReadingCorpus = "corpus"
	// ReadingModel: no sign data is configured; the model read the signs.
	ReadingModel = "model"
)

// HieroglyphReading is a proposed reading. It is not a scholarly
// transcription and must be checked against the source image or inscription.
type HieroglyphReading struct {
	Transliteration string `json:"transliteration"`
	English         string `json:"english"`
	Notes           string `json:"notes,omitempty"`
	// Model wrote the English; VisionModel identified the signs of an image.
	Model       string `json:"model"`
	VisionModel string `json:"vision_model,omitempty"`
	Method      string `json:"method"`
	// Hieroglyphs is the Unicode text that was read: the input, or the signs
	// the vision model reported for an image.
	Hieroglyphs string      `json:"hieroglyphs,omitempty"`
	Words       []GlyphWord `json:"words,omitempty"`
	// Warnings are problems a reader must know about, e.g. a discarded
	// model answer or signs no reading is known for.
	Warnings []string `json:"warnings,omitempty"`
}

// HieroglyphReader reads hieroglyphic Unicode text or an image. With Glyphs
// set, signs are read deterministically from the corpus and the models only
// identify signs in images and word the English; without it, a multimodal
// model reads everything (unchecked).
type HieroglyphReader struct {
	BaseURL string
	Model   string
	APIKey  string
	HTTP    *http.Client
	// Glyphs reads Unicode hieroglyphs from the corpus. Optional.
	Glyphs *GlyphReader
	// Text, if set, writes the English from a fixed transliteration
	// (a text model is better at this than a small vision model); TextModel
	// names it. Default: the vision model.
	Text      Chatter
	TextModel string
}

func (c *HieroglyphReader) ModelName() string { return c.Model }

const hieroglyphSystem = `You are an assistant helping read ancient Egyptian inscriptions. Analyze only the hieroglyphic text or image supplied by the user. Return JSON with exactly these string fields: transliteration, english, notes. Use standard Egyptological transliteration for the signs you can identify. Give a cautious, concise English translation. Do not invent missing or damaged signs or force a fluent translation when the text is unclear. Put unclear signs, uncertain word boundaries, direction/layout ambiguity, image limitations, and significant alternative readings in notes. If no reading is supportable, leave transliteration and english empty and explain in notes. This is a machine proposal, not an authoritative scholarly reading.`

const signSystem = `You identify ancient Egyptian hieroglyphs in images. Do not transliterate or translate. List every hieroglyph you can see, in reading order (signs face the start of the line; read top to bottom within a group), with its Gardiner sign-list code (for example A1, D21, G17, N35, S34, X8, Aa1) and a few words describing what it depicts. Skip signs you cannot identify and say so in notes. Reply with a JSON object {"signs": [{"code": "...", "description": "..."}], "notes": "..."}.`

const glossSystem = `You translate Middle Egyptian into English. The transliteration was read from the hieroglyphs with a corpus and is fixed: do not change, add or drop words. Use the listed dictionary meanings. Give one cautious, literal English rendering; if the words do not form a clear sentence, give the meanings joined with " / ". Reply with a JSON object {"english": "...", "notes": "..."} where notes is one short sentence on uncertainty. The english field must be English words, never transliteration.`

func (c *HieroglyphReader) ReadText(ctx context.Context, text string) (*HieroglyphReading, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("hieroglyphic text is required")
	}
	if c.Glyphs == nil {
		content := []any{map[string]string{"type": "text", "text": "Read and translate these hieroglyphic characters:\n" + text}}
		return c.modelReading(ctx, content)
	}
	a, err := c.Glyphs.Read(text)
	if err != nil {
		return nil, fmt.Errorf("hieroglyphic text is required: %w", err)
	}
	return c.fromAnalysis(ctx, a, text, nil)
}

func (c *HieroglyphReader) ReadImage(ctx context.Context, mediaType string, image []byte) (*HieroglyphReading, error) {
	if len(image) == 0 {
		return nil, errors.New("image is empty")
	}
	dataURL := "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(image)
	if c.Glyphs == nil {
		content := []any{
			map[string]string{"type": "text", "text": "Read the ancient Egyptian hieroglyphs visible in this image, preserve the reading order if possible, and translate them into English."},
			map[string]any{"type": "image_url", "image_url": map[string]string{"url": dataURL, "detail": "high"}},
		}
		return c.modelReading(ctx, content)
	}
	reply, err := c.chat(ctx, signSystem, []any{
		map[string]string{"type": "text", "text": "Identify the hieroglyphs in this image."},
		map[string]any{"type": "image_url", "image_url": map[string]string{"url": dataURL, "detail": "high"}},
	})
	if err != nil {
		return nil, err
	}
	var seen struct {
		Signs []json.RawMessage `json:"signs"`
		Notes string            `json:"notes"`
	}
	if err := decodeObject(reply, &seen); err != nil {
		return nil, fmt.Errorf("vision model returned an unreadable result: %w", err)
	}
	var glyphs []rune
	described, doubtful := map[rune]string{}, map[rune]bool{}
	var warnings, unknown []string
	for _, raw := range seen.Signs {
		s, ok := parseSeenSign(raw)
		if !ok {
			continue
		}
		r, note, doubt, ok := c.Glyphs.ResolveSign(s.Code, s.Description)
		if !ok {
			if strings.ContainsAny(s.Code, "0123456789") || s.Description != "" {
				unknown = append(unknown, strings.TrimSpace(s.Code+" "+s.Description))
			}
			continue
		}
		switch {
		case doubt:
			warnings = append(warnings, "Sign "+string(r)+" is uncertain and was not read: "+note+".")
			doubtful[r] = true
		case note != "":
			warnings = append(warnings, "Sign "+string(r)+": "+note+".")
		}
		glyphs = append(glyphs, r)
		described[r] = strings.TrimSpace(s.Description)
	}
	if len(unknown) > 0 {
		warnings = append(warnings, "The vision model reported signs that match no known sign and were ignored: "+strings.Join(unknown, "; ")+".")
	}
	if len(glyphs) == 0 {
		return &HieroglyphReading{Method: ReadingCorpus, VisionModel: c.Model, Model: c.textModel(),
			Notes: strings.TrimSpace(seen.Notes), Warnings: append(warnings, "No hieroglyphs were identified in the image.")}, nil
	}
	warnings = append(warnings, "The signs were identified by a vision model. Compare each sign below with the image: a wrong sign gives a wrong reading.")
	a, err := c.Glyphs.Read(string(glyphs))
	if err != nil {
		return nil, err
	}
	a.MarkDoubtful(doubtful)
	for i := range a.Words {
		for j := range a.Words[i].Signs {
			r := []rune(a.Words[i].Signs[j].Glyph)[0]
			a.Words[i].Signs[j].Seen = described[r]
		}
	}
	res, err := c.fromAnalysis(ctx, a, string(glyphs), warnings)
	if err != nil {
		return nil, err
	}
	res.VisionModel = c.Model
	if n := strings.TrimSpace(seen.Notes); n != "" {
		res.Notes = strings.TrimSpace(n + " " + res.Notes)
	}
	return res, nil
}

type seenSign struct {
	Code        string `json:"code"`
	Description string `json:"description"`
}

// parseSeenSign accepts {"code": "S34", "description": "ankh"} or, as small
// models also answer, a string such as "S34 ankh" or "S34: ankh".
func parseSeenSign(raw json.RawMessage) (seenSign, bool) {
	var s seenSign
	if err := json.Unmarshal(raw, &s); err == nil {
		s.Description = cleanSeen(s.Description)
		return s, strings.TrimSpace(s.Code+s.Description) != ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return s, false
	}
	code, rest, _ := strings.Cut(strings.TrimSpace(text), " ")
	s.Code = strings.Trim(code, ":,;-()")
	s.Description = cleanSeen(strings.TrimLeft(rest, ":-–— "))
	return s, s.Code != ""
}

// cleanSeen drops JSON debris a small model leaves in a description
// ("… 'life'}]}, {").
func cleanSeen(d string) string {
	return strings.TrimSpace(strings.TrimRight(strings.TrimSpace(d), "{}[],\"' "))
}

// fromAnalysis completes a corpus reading: the English from a model given
// the fixed transliteration and dictionary meanings.
func (c *HieroglyphReader) fromAnalysis(ctx context.Context, a *GlyphAnalysis, hieroglyphs string, warnings []string) (*HieroglyphReading, error) {
	res := &HieroglyphReading{Method: ReadingCorpus, Model: c.textModel(), Hieroglyphs: hieroglyphs,
		Transliteration: a.Transliteration, Words: a.Words}
	var unread, signOnly []string
	for _, w := range a.Words {
		switch w.Method {
		case GlyphUnread:
			if len(w.Signs) == 0 || !w.Signs[0].Doubtful {
				unread = append(unread, w.Hieroglyphs)
			}
		case GlyphSignValue:
			signOnly = append(signOnly, w.Form)
		}
	}
	if len(unread) > 0 {
		warnings = append(warnings, "No reading is known for "+strings.Join(unread, " ")+" (shown as ?).")
	}
	if len(signOnly) > 0 {
		warnings = append(warnings, "Not attested as a word in the corpus, read by sign value only: "+strings.Join(signOnly, ", ")+".")
	}
	if a.Read > 0 {
		var user strings.Builder
		fmt.Fprintf(&user, "Transliteration: %s\nWords:\n", a.Transliteration)
		for _, w := range a.Words {
			switch {
			case w.Form == "":
				continue
			case w.Gloss != "":
				fmt.Fprintf(&user, "- %s: %s\n", w.Form, oneLine(w.Gloss))
			default:
				fmt.Fprintf(&user, "- %s: (no dictionary meaning found)\n", w.Form)
			}
		}
		var out struct {
			English string `json:"english"`
			Notes   string `json:"notes"`
		}
		reply, err := c.chatText(ctx, glossSystem, user.String())
		if err != nil {
			return nil, err
		}
		if err := decodeObject(reply, &out); err != nil {
			return nil, fmt.Errorf("model returned an unreadable result: %w", err)
		}
		res.English, res.Notes = strings.TrimSpace(out.English), strings.TrimSpace(out.Notes)
		if bad := notEnglish(res.English, res.Transliteration); bad != "" {
			warnings = append(warnings, bad)
			res.English = ""
		}
	}
	res.Warnings = warnings
	return res, nil
}

// modelReading is the unchecked path without sign data: the model reads
// the signs itself. Its English is still checked.
func (c *HieroglyphReader) modelReading(ctx context.Context, content []any) (*HieroglyphReading, error) {
	reply, err := c.chat(ctx, hieroglyphSystem, content)
	if err != nil {
		return nil, err
	}
	var reading HieroglyphReading
	if err := decodeObject(reply, &reading); err != nil {
		return nil, fmt.Errorf("vision model returned an unreadable result: %w", err)
	}
	reading.Transliteration = strings.TrimSpace(reading.Transliteration)
	reading.English = strings.TrimSpace(reading.English)
	reading.Notes = strings.TrimSpace(reading.Notes)
	reading.Model, reading.Method = c.Model, ReadingModel
	reading.Words, reading.Hieroglyphs, reading.VisionModel = nil, "", ""
	reading.Warnings = []string{"No sign data is configured (NABU_TLA_CORPUS): the model read the signs itself, unchecked."}
	if bad := notEnglish(reading.English, reading.Transliteration); bad != "" {
		reading.Warnings = append(reading.Warnings, bad)
		reading.English = ""
	}
	if reading.Transliteration == "" && reading.English == "" && reading.Notes == "" {
		return nil, errors.New("vision model returned no reading or explanation")
	}
	return &reading, nil
}

// egyptologicalLetters are transliteration letters English never uses.
const egyptologicalLetters = "ꜣꜢꜥꜤḥḤḫḪẖšŠṯṮḏḎꞽꞼỉỈḳṱ="

// notEnglish returns why english is not plausibly English ("" if it is):
// a model may put a transliteration in the English field.
func notEnglish(english, translit string) string {
	if english == "" {
		return ""
	}
	reason := fmt.Sprintf("The model's English (%q) looks like a transliteration, not English, and was discarded.", english)
	if strings.ContainsAny(english, egyptologicalLetters) {
		return reason
	}
	// Marks under letters (ḍ, i̯, ḫ written with a combining mark) belong to
	// transliteration, not English.
	for _, r := range norm.NFD.String(english) {
		if r >= 0x0316 && r <= 0x0333 {
			return reason
		}
	}
	if f := foldLatin(english); f != "" && f == foldLatin(translit) {
		return reason
	}
	words, vowelled := 0, 0
	for _, w := range strings.FieldsFunc(english, func(r rune) bool { return !unicode.IsLetter(r) }) {
		words++
		if strings.ContainsAny(strings.ToLower(w), "aeiouy") {
			vowelled++
		}
	}
	if words > 0 && 2*vowelled < words {
		return reason
	}
	return ""
}

// foldLatin lowercases s and keeps only base Latin letters, so that "ḥw.t"
// and "hwt" compare equal.
func foldLatin(s string) string {
	var b strings.Builder
	for _, r := range norm.NFD.String(strings.ToLower(s)) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (c *HieroglyphReader) textModel() string {
	if c.Text != nil && c.TextModel != "" {
		return c.TextModel
	}
	return c.Model
}

func (c *HieroglyphReader) chatText(ctx context.Context, system, user string) (string, error) {
	if c.Text != nil {
		return c.Text.Chat(ctx, []Message{{Role: "system", Content: system}, {Role: "user", Content: user}},
			ChatOptions{JSON: true, MaxTokens: 400})
	}
	return c.chat(ctx, system, []any{map[string]string{"type": "text", "text": user}})
}

// chat sends one request to the vision model and returns its reply text.
func (c *HieroglyphReader) chat(ctx context.Context, system string, content []any) (string, error) {
	if strings.TrimSpace(c.BaseURL) == "" || strings.TrimSpace(c.Model) == "" {
		return "", errors.New("vision model endpoint and model name are required")
	}
	body, err := json.Marshal(map[string]any{
		"model": c.Model,
		"messages": []any{
			map[string]string{"role": "system", "content": system},
			map[string]any{"role": "user", "content": content},
		},
		"temperature":     0,
		"stream":          false,
		"response_format": map[string]string{"type": "json_object"},
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	httpClient := c.HTTP
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return "", &LLMError{Msg: "vision request failed", Err: err}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxReplyBytes))
	if err != nil {
		return "", &LLMError{Msg: "reading vision reply", Err: err}
	}
	if res.StatusCode/100 != 2 {
		return "", &LLMError{Status: res.StatusCode, Msg: snippet(raw)}
	}
	var response struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || len(response.Choices) == 0 {
		return "", &LLMError{Msg: "vision reply is not a chat completion", Err: err}
	}
	return response.Choices[0].Message.Content, nil
}
