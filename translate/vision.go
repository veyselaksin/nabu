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
)

// HieroglyphReading is a machine-proposed reading. It is not a scholarly
// transcription and must be checked against the source image or inscription.
type HieroglyphReading struct {
	Transliteration string `json:"transliteration"`
	English         string `json:"english"`
	Notes           string `json:"notes,omitempty"`
	Model           string `json:"model"`
}

// HieroglyphReader reads hieroglyphic unicode or an image using a multimodal
// OpenAI-compatible chat-completions endpoint.
type HieroglyphReader struct {
	BaseURL string
	Model   string
	APIKey  string
	HTTP    *http.Client
}

func (c *HieroglyphReader) ModelName() string { return c.Model }

const hieroglyphSystem = `You are an assistant helping read ancient Egyptian inscriptions. Analyze only the hieroglyphic text or image supplied by the user. Return JSON with exactly these string fields: transliteration, english, notes. Use standard Egyptological transliteration for the signs you can identify. Give a cautious, concise English translation. Do not invent missing or damaged signs or force a fluent translation when the text is unclear. Put unclear signs, uncertain word boundaries, direction/layout ambiguity, image limitations, and significant alternative readings in notes. If no reading is supportable, leave transliteration and english empty and explain in notes. This is a machine proposal, not an authoritative scholarly reading.`

func (c *HieroglyphReader) ReadText(ctx context.Context, text string) (*HieroglyphReading, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("hieroglyphic text is required")
	}
	content := []any{map[string]string{"type": "text", "text": "Read and translate these hieroglyphic characters:\n" + text}}
	return c.complete(ctx, content)
}

func (c *HieroglyphReader) ReadImage(ctx context.Context, mediaType string, image []byte) (*HieroglyphReading, error) {
	if len(image) == 0 {
		return nil, errors.New("image is empty")
	}
	dataURL := "data:" + mediaType + ";base64," + base64.StdEncoding.EncodeToString(image)
	content := []any{
		map[string]string{"type": "text", "text": "Read the ancient Egyptian hieroglyphs visible in this image, preserve the reading order if possible, and translate them into English."},
		map[string]any{"type": "image_url", "image_url": map[string]string{"url": dataURL, "detail": "high"}},
	}
	return c.complete(ctx, content)
}

func (c *HieroglyphReader) complete(ctx context.Context, content []any) (*HieroglyphReading, error) {
	if strings.TrimSpace(c.BaseURL) == "" || strings.TrimSpace(c.Model) == "" {
		return nil, errors.New("vision model endpoint and model name are required")
	}
	body, err := json.Marshal(map[string]any{
		"model": c.Model,
		"messages": []any{
			map[string]string{"role": "system", "content": hieroglyphSystem},
			map[string]any{"role": "user", "content": content},
		},
		"temperature":     0,
		"stream":          false,
		"response_format": map[string]string{"type": "json_object"},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, err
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
		return nil, &LLMError{Msg: "vision request failed", Err: err}
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxReplyBytes))
	if err != nil {
		return nil, &LLMError{Msg: "reading vision reply", Err: err}
	}
	if res.StatusCode/100 != 2 {
		return nil, &LLMError{Status: res.StatusCode, Msg: snippet(raw)}
	}
	var response struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &response); err != nil || len(response.Choices) == 0 {
		return nil, &LLMError{Msg: "vision reply is not a chat completion", Err: err}
	}
	var reading HieroglyphReading
	if err := decodeObject(response.Choices[0].Message.Content, &reading); err != nil {
		return nil, fmt.Errorf("vision model returned an unreadable result: %w", err)
	}
	reading.Transliteration = strings.TrimSpace(reading.Transliteration)
	reading.English = strings.TrimSpace(reading.English)
	reading.Notes = strings.TrimSpace(reading.Notes)
	reading.Model = c.Model
	if reading.Transliteration == "" && reading.English == "" && reading.Notes == "" {
		return nil, errors.New("vision model returned no reading or explanation")
	}
	return &reading, nil
}
