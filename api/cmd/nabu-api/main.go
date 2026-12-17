// Command nabu-api serves the Nabu HTTP API. Configuration is read from
// environment variables; see internal/config.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/veyselaksin/nabu/api/internal/config"
	"github.com/veyselaksin/nabu/api/internal/server"
	"github.com/veyselaksin/nabu/data/tla"
	"github.com/veyselaksin/nabu/data/unikemet"
	"github.com/veyselaksin/nabu/g2p"
	"github.com/veyselaksin/nabu/g2p/rules"
	"github.com/veyselaksin/nabu/script"
	"github.com/veyselaksin/nabu/translate"
	"github.com/veyselaksin/nabu/tts"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "nabu-api:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.FromEnv(os.Getenv)
	if err != nil {
		return err
	}

	hopts := &slog.HandlerOptions{Level: cfg.LogLevel}
	var handler slog.Handler = slog.NewJSONHandler(os.Stdout, hopts)
	if cfg.LogFormat == "text" {
		handler = slog.NewTextHandler(os.Stdout, hopts)
	}
	log := slog.New(handler)
	slog.SetDefault(log)

	source := "embedded"
	var sets []*g2p.RuleSet
	if cfg.RulesDir != "" {
		source = cfg.RulesDir
		sets, err = g2p.LoadFS(os.DirFS(cfg.RulesDir))
	} else {
		sets, err = g2p.LoadFS(rules.FS)
	}
	if err != nil {
		return fmt.Errorf("loading rule sets: %w", err)
	}
	if len(sets) == 0 {
		return fmt.Errorf("no rule sets found (source: %s)", source)
	}
	historical, err := g2p.Historical(cfg.PronunciationLexicon)
	if err != nil {
		return fmt.Errorf("loading pronunciation lexicon: %w", err)
	}
	sets = append(sets, historical)
	for _, rs := range sets {
		log.Info("loaded rule set", "id", rs.ID, "version", rs.Version, "source", source)
	}

	opts := server.Options{
		Logger:         log,
		MaxTextRunes:   cfg.MaxTextRunes,
		RequestTimeout: cfg.RequestTimeout,
	}
	// The TLA corpus serves translation (retrieval, vocabulary check) and the
	// hieroglyph reader (attested spellings). Read it once.
	var sentences []tla.Sentence
	if cfg.TLACorpus != "" {
		if sentences, err = translate.ReadTLA(cfg.TLACorpus); err != nil {
			return fmt.Errorf("loading TLA corpus (NABU_TLA_CORPUS): %w", err)
		}
	}
	var reader *translate.HieroglyphReader
	if cfg.VisionURL != "" {
		reader = &translate.HieroglyphReader{BaseURL: cfg.VisionURL, Model: cfg.VisionModel, APIKey: cfg.LLMAPIKey, HTTP: &http.Client{Timeout: cfg.TranslateTimeout}}
		if sentences != nil {
			var signs map[rune]*unikemet.Record
			if cfg.Unikemet != "" {
				if signs, err = translate.LoadUnikemet(cfg.Unikemet); err != nil {
					return fmt.Errorf("loading Unikemet (NABU_UNIKEMET): %w", err)
				}
			}
			reader.Glyphs = translate.NewGlyphReader(sentences, signs)
			log.Info("hieroglyphs are read from the corpus", "spellings", reader.Glyphs.Spellings(), "sign_data", reader.Glyphs.HasSignData())
		} else {
			log.Warn("NABU_TLA_CORPUS is not set: the vision model reads hieroglyphs unchecked")
		}
		opts.Reader = reader
		log.Info("hieroglyph reader enabled", "vision_url", cfg.VisionURL, "vision_model", cfg.VisionModel)
	} else {
		log.Info("hieroglyph reader disabled: configure NABU_VISION_URL and NABU_VISION_MODEL")
	}
	if cfg.TTSModel != "" {
		// A configured but unloadable model is a deployment error: fail fast.
		model, err := tts.Open(cfg.TTSModel, tts.Options{
			LibraryPath:    cfg.ORTLibrary,
			IntraOpThreads: cfg.TTSThreads,
		})
		if err != nil {
			return fmt.Errorf("loading TTS model (NABU_TTS_MODEL): %w", err)
		}
		defer model.Close()
		info := model.Info()
		log.Info("loaded TTS model", "name", info.Name, "path", cfg.TTSModel, "sample_rate", info.SampleRate,
			"speakers", len(info.Speakers), "languages", info.Languages)
		opts.Synthesizer = model
	} else {
		log.Warn("speech synthesis disabled: NABU_TTS_MODEL is not set; POST /v1/speak will return 503")
	}

	// The sign list is embedded; a lexicon is optional. A configured but
	// unreadable lexicon is a deployment error: fail fast.
	var lex *script.Lexicon
	if cfg.Lexicon != "" {
		if lex, err = script.LoadLexicon(cfg.Lexicon); err != nil {
			return fmt.Errorf("loading lexicon (NABU_LEXICON): %w", err)
		}
		log.Info("loaded lexicon", "id", lex.Source.ID, "forms", lex.Len(), "license", lex.Source.License,
			"path", cfg.Lexicon)
	} else {
		log.Info("no lexicon (NABU_LEXICON unset): /v1/render spells every word phonetically")
	}
	if opts.Renderer, err = script.Egyptian(lex); err != nil {
		return fmt.Errorf("loading hieroglyph sign list: %w", err)
	}

	opts.TranslateTimeout = cfg.TranslateTimeout
	if cfg.LLMURL != "" {
		index := translate.NewIndex(sentences)
		client := &translate.Client{BaseURL: cfg.LLMURL, Model: cfg.LLMModel, APIKey: cfg.LLMAPIKey,
			HTTP: &http.Client{}}
		topts := translate.Options{}
		retrieval := "bm25"
		if cfg.RAGIndex != "" {
			if _, err := os.Stat(cfg.RAGIndex); err != nil {
				log.Warn("vector index not found; retrieval is BM25 only (build it: make corpus rag-index)", "path", cfg.RAGIndex)
			} else {
				vx, err := translate.LoadQdrant(context.Background(), cfg.RAGIndex, translate.QdrantOptions{
					URL: cfg.VectorURL, Collection: cfg.VectorCollection, APIKey: cfg.VectorAPIKey,
				})
				if err != nil {
					return fmt.Errorf("loading vector index (NABU_RAG_INDEX): %w", err)
				}
				if vx.ManifestInfo().Model != cfg.EmbedModel {
					return fmt.Errorf("vector index %s was built with %s, but NABU_EMBED_MODEL is %s", cfg.RAGIndex, vx.ManifestInfo().Model, cfg.EmbedModel)
				}
				topts.Vectors = vx
				topts.Embedder = &translate.Client{BaseURL: cfg.EmbedURL, Model: cfg.EmbedModel, APIKey: cfg.LLMAPIKey, HTTP: &http.Client{}}
				retrieval = "hybrid"
				log.Info("vector database loaded", "collection", cfg.VectorCollection, "url", cfg.VectorURL, "docs", vx.Len(), "dims", vx.ManifestInfo().Dims,
					"embed_model", cfg.EmbedModel, "embed_url", cfg.EmbedURL)
			}
		}
		translator := translate.New(client, index, topts)
		opts.Translator = translator
		if reader != nil {
			// The text model words the English of hieroglyph readings, with
			// meanings from the dictionary the vector index holds.
			reader.Text, reader.TextModel = client, cfg.LLMModel
			if reader.Glyphs != nil {
				reader.Glyphs.Gloss = translator.LemmaGloss
			}
		}
		opts.TranslatorPing = client
		log.Info("translation enabled", "llm_url", cfg.LLMURL, "model", cfg.LLMModel, "retrieval", retrieval,
			"examples", index.Len(), "forms", index.Forms(), "corpus", cfg.TLACorpus)
		// The model server may start later; report it without failing.
		pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := client.Ping(pingCtx); err != nil {
			log.Warn("language model server not reachable yet; /v1/translate will fail until it is", "err", err)
		}
		cancel()
	} else {
		log.Info("translation disabled: NABU_LLM_URL is not set; POST /v1/translate will return 503")
	}

	srv, err := server.New(sets, opts)
	if err != nil {
		return err
	}

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      max(cfg.RequestTimeout, cfg.TranslateTimeout) + 5*time.Second,
		IdleTimeout:       60 * time.Second,
		ErrorLog:          slog.NewLogLogger(handler, slog.LevelWarn),
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errc := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.Addr)
		errc <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return fmt.Errorf("shutdown: %w", err)
		}
	}
	return nil
}
