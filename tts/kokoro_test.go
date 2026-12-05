package tts

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestKokoroTokenize(t *testing.T) {
	voice := &kokoroVoice{vocab: map[rune]int64{' ': 1, 'ħ': 8, 'ʕ': 7, 'ç': 9, 'ʧ': 10, 'ʤ': 11}}
	for _, input := range []string{"ħ ʕ ç t͡ʃd͡ʒ", "\tħ  ʕ c\u0327 t͜ʃd͜ʒ\n"} {
		got, err := voice.tokenize(input)
		want := []int64{8, 1, 7, 1, 9, 1, 10, 11}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("tokenize(%q) = %v, %v; want %v", input, got, err, want)
		}
	}
	if _, err := voice.tokenize("ħʔ"); !errors.Is(err, ErrUnknownSymbol) {
		t.Fatalf("unsupported sound was not rejected: %v", err)
	}
}

func TestKokoroDescriptor(t *testing.T) {
	for _, fault := range []string{"none", "model checksum", "voice checksum", "truncated voice", "duplicate token"} {
		t.Run(fault, func(t *testing.T) {
			dir := t.TempDir()
			model, style := []byte("test model"), make([]byte, 510*256*4)
			if fault == "truncated voice" {
				style = style[:256]
			}
			config := kokoroConfig{
				Format: "nabu-kokoro-v1", Name: "test", Model: "voice.onnx", Voice: "voice.f32",
				ModelSHA256: fmt.Sprintf("%x", sha256.Sum256(model)), VoiceSHA256: fmt.Sprintf("%x", sha256.Sum256(style)),
				Speaker: "test", Language: "ar", SampleRate: 24000, Vocab: map[string]int64{" ": 1, "ħ": 8},
			}
			if fault == "model checksum" {
				config.ModelSHA256 = strings.Repeat("0", 64)
			}
			if fault == "voice checksum" {
				config.VoiceSHA256 = strings.Repeat("0", 64)
			}
			if fault == "duplicate token" {
				config.Vocab["ʕ"] = 8
			}
			raw, err := json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			for name, data := range map[string][]byte{"voice.onnx": model, "voice.f32": style, "model.json": raw} {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			_, voice, err := loadKokoro(filepath.Join(dir, "model.json"))
			if fault == "none" {
				if err != nil {
					t.Fatal(err)
				}
				if len(voice.styles) != 510*256 || voice.vocab['ħ'] != 8 {
					t.Fatal("incorrect voice data")
				}
			} else if err == nil {
				t.Fatalf("accepted %s", fault)
			}
		})
	}
}
