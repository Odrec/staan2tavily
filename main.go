// Command staan2tavily offers a Tavily-compatible search and extract API
// backed by Staan.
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

	"github.com/virtUOS/staan2tavily/internal/cache"
	"github.com/virtUOS/staan2tavily/internal/config"
	"github.com/virtUOS/staan2tavily/internal/fetch"
	"github.com/virtUOS/staan2tavily/internal/server"
	"github.com/virtUOS/staan2tavily/internal/staan"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("exiting", "error", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	cfg, err := config.FromEnv()
	if err != nil {
		return fmt.Errorf("configuration: %w", err)
	}

	srv := server.New(cfg,
		staan.New(cfg.StaanBaseURL, cfg.StaanAPIKey, cfg.StaanTimeout),
		cache.New(cfg.CacheTTL, cfg.CacheMaxBytes),
		fetch.New(fetch.Options{
			Timeout:      cfg.FetchTimeout,
			MaxBytes:     cfg.FetchMaxBytes,
			AllowedPorts: cfg.FetchAllowedPorts,
			BlockedCIDRs: cfg.FetchBlockedCIDRs,
			UserAgent:    cfg.FetchUserAgent,
		}),
		log,
	)

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      max(cfg.StaanTimeout*2, cfg.ExtractTimeout) + 10*time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.ListenAddr, "staan_mode", cfg.StaanMode,
			"extract_content_mode", cfg.ExtractContentMode, "clients", len(cfg.APIKeys))
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
