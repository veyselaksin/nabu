package tts

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	ort "github.com/yalue/onnxruntime_go"
	"golang.org/x/text/unicode/norm"
)

type kokoroConfig struct {
	Format      string           `json:"format"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Model       string           `json:"model"`
	ModelSHA256 string           `json:"model_sha256"`
	Voice       string           `json:"voice"`
	VoiceSHA256 string           `json:"voice_sha256"`
	Speaker     string           `json:"speaker"`
	Language    string           `json:"language"`
	SampleRate  int              `json:"sample_rate"`
	Vocab       map[string]int64 `json:"vocab"`
}

type kokoroVoice struct {
	vocab  map[rune]int64
	styles []float32
}

func verifiedFile(path, expected string) error {
	if len(expected) != 64 {
		return fmt.Errorf("tts: missing SHA-256 for %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return err
	}
	if hex.EncodeToString(digest.Sum(nil)) != expected {
		return fmt.Errorf("tts: SHA-256 mismatch for %s; reinstall the pretrained voice", path)
	}
	return nil
}

func loadKokoro(path string) (kokoroConfig, *kokoroVoice, error) {
	var config kokoroConfig
	raw, err := os.ReadFile(path)
	if err != nil {
		return config, nil, err
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		return config, nil, fmt.Errorf("tts: reading pretrained voice configuration: %w", err)
	}
	if config.Format != "nabu-kokoro-v1" || config.Name == "" || config.Speaker == "" ||
		config.Language == "" || config.SampleRate != 24000 || config.Model == "" || config.Voice == "" {
		return config, nil, fmt.Errorf("tts: invalid pretrained voice configuration: %s", path)
	}
	resolve := func(filename string) string {
		if filepath.IsAbs(filename) {
			return filename
		}
		return filepath.Join(filepath.Dir(path), filename)
	}
	config.Model, config.Voice = resolve(config.Model), resolve(config.Voice)
	if err := verifiedFile(config.Model, config.ModelSHA256); err != nil {
		return config, nil, err
	}
	if err := verifiedFile(config.Voice, config.VoiceSHA256); err != nil {
		return config, nil, err
	}
	voice := &kokoroVoice{vocab: map[rune]int64{}}
	seen := map[int64]bool{}
	for symbol, token := range config.Vocab {
		if !utf8.ValidString(symbol) || utf8.RuneCountInString(symbol) != 1 || token <= 0 || token >= 178 || seen[token] {
			return config, nil, fmt.Errorf("tts: invalid pretrained vocabulary entry %q: %d", symbol, token)
		}
		character, _ := utf8.DecodeRuneInString(symbol)
		voice.vocab[character] = token
		seen[token] = true
	}
	if voice.vocab[' '] == 0 {
		return config, nil, fmt.Errorf("tts: pretrained vocabulary has no word boundary")
	}
	data, err := os.ReadFile(config.Voice)
	if err != nil {
		return config, nil, err
	}
	if len(data) != 510*256*4 {
		return config, nil, fmt.Errorf("tts: expected 510 × 256 float32 voice values, got %d bytes", len(data))
	}
	voice.styles = make([]float32, len(data)/4)
	for index := range voice.styles {
		value := math.Float32frombits(binary.LittleEndian.Uint32(data[index*4:]))
		if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
			return config, nil, fmt.Errorf("tts: non-finite voice value at index %d", index)
		}
		voice.styles[index] = value
	}
	return config, voice, nil
}

func openKokoro(path string, opts Options) (*Model, error) {
	config, voice, err := loadKokoro(path)
	if err != nil {
		return nil, err
	}
	inputs, outputs, err := ort.GetInputOutputInfo(config.Model)
	if err != nil {
		return nil, err
	}
	if len(inputs) != 3 || len(outputs) != 1 || outputs[0].Name != "audio" || outputs[0].DataType != ort.TensorElementDataTypeFloat {
		return nil, fmt.Errorf("tts: unexpected Kokoro model signature")
	}
	expected := map[string]ort.TensorElementDataType{
		"input_ids": ort.TensorElementDataTypeInt64,
		"ref_s":     ort.TensorElementDataTypeFloat,
		"speed":     ort.TensorElementDataTypeFloat,
	}
	for _, input := range inputs {
		dataType, found := expected[input.Name]
		if !found || input.DataType != dataType {
			return nil, fmt.Errorf("tts: unexpected Kokoro input %s", input.Name)
		}
		delete(expected, input.Name)
	}
	options, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer options.Destroy()
	threads := opts.IntraOpThreads
	if threads <= 0 {
		threads = 4
	}
	if err := options.SetIntraOpNumThreads(threads); err != nil {
		return nil, err
	}
	session, err := ort.NewDynamicAdvancedSession(config.Model, []string{"input_ids", "ref_s", "speed"}, []string{"audio"}, options)
	if err != nil {
		return nil, fmt.Errorf("tts: loading pretrained model: %w", err)
	}
	limit := 510
	if opts.MaxTokens > 0 {
		limit = min(limit, opts.MaxTokens)
	}
	return &Model{
		info: Info{Name: config.Name, Description: config.Description, Path: path, SampleRate: config.SampleRate,
			Speakers: []string{config.Speaker}, Languages: []string{config.Language}},
		symbols: DefaultSymbols(), maxTokens: limit, session: session, kokoro: voice,
	}, nil
}

func (voice *kokoroVoice) tokenize(ipa string) ([]int64, error) {
	if !utf8.ValidString(ipa) {
		return nil, fmt.Errorf("tts: IPA is not valid UTF-8")
	}
	text := norm.NFC.String(strings.Join(strings.Fields(ipa), " "))
	text = strings.NewReplacer("t͡ʃ", "ʧ", "d͡ʒ", "ʤ", "t͜ʃ", "ʧ", "d͜ʒ", "ʤ").Replace(text)
	var tokens []int64
	for _, character := range text {
		token, found := voice.vocab[character]
		if !found {
			return nil, fmt.Errorf("%w: %q (U+%04X) is unsupported by the pretrained voice", ErrUnknownSymbol, character, character)
		}
		tokens = append(tokens, token)
	}
	return tokens, nil
}
