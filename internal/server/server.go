// Package server implements the Tavily-compatible HTTP API.
package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"expvar"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/virtUOS/staan2tavily/internal/cache"
	"github.com/virtUOS/staan2tavily/internal/config"
	"github.com/virtUOS/staan2tavily/internal/fetch"
	"github.com/virtUOS/staan2tavily/internal/staan"
)

const maxRequestBytes = 1 << 20

// Searcher is the part of the Staan client the server uses.
type Searcher interface {
	Search(ctx context.Context, req *staan.SearchRequest) (*staan.SearchResponse, error)
}

// Fetcher is the part of the local fetcher the server uses.
type Fetcher interface {
	Fetch(ctx context.Context, rawURL string) (*fetch.Page, error)
}

// Server holds the dependencies of the HTTP handlers.
type Server struct {
	cfg     *config.Config
	staan   Searcher
	cache   *cache.Cache
	fetcher Fetcher
	log     *slog.Logger
	keys    []hashedKey
}

type hashedKey struct {
	name string
	hash [32]byte
}

// New creates a server.
func New(cfg *config.Config, s Searcher, c *cache.Cache, f Fetcher, log *slog.Logger) *Server {
	srv := &Server{cfg: cfg, staan: s, cache: c, fetcher: f, log: log}
	for _, k := range cfg.APIKeys {
		srv.keys = append(srv.keys, hashedKey{name: k.Name, hash: sha256.Sum256([]byte(k.Key))})
	}
	return srv
}

// Handler returns the HTTP handler with all routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /search", s.handleSearch)
	mux.HandleFunc("POST /extract", s.handleExtract)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.Handle("GET /debug/vars", expvar.Handler())
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	return mux
}

// authenticate returns the name of the matching client key. The key comes
// from the Authorization header or, for older Tavily clients, from api_key
// in the body. Every configured key is compared, in constant time.
func (s *Server) authenticate(r *http.Request, bodyKey string) (string, bool) {
	key := bodyKey
	if h := r.Header.Get("Authorization"); h != "" {
		scheme, token, _ := strings.Cut(h, " ")
		if strings.EqualFold(scheme, "Bearer") {
			key = strings.TrimSpace(token)
		}
	}
	if key == "" {
		return "", false
	}
	sum := sha256.Sum256([]byte(key))
	name, found := "", 0
	for _, k := range s.keys {
		if subtle.ConstantTimeCompare(sum[:], k.hash[:]) == 1 {
			name, found = k.name, 1
		}
	}
	return name, found == 1
}

// decodeBody reads a JSON body into v. It returns the api_key field so
// authentication can happen before validation.
func decodeBody(w http.ResponseWriter, r *http.Request, v any) error {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	if err != nil {
		return fmt.Errorf("request body too large or unreadable")
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return fmt.Errorf("request body is empty")
	}
	if err := json.Unmarshal(data, v); err != nil {
		var typeErr *json.UnmarshalTypeError
		if errors.As(err, &typeErr) && typeErr.Field != "" {
			return fmt.Errorf("invalid type for field %q", typeErr.Field)
		}
		return fmt.Errorf("invalid JSON body")
	}
	return nil
}

type errorBody struct {
	Detail struct {
		Error string `json:"error"`
	} `json:"detail"`
}

// writeError answers in Tavily's error format.
func writeError(w http.ResponseWriter, status int, msg string) {
	var b errorBody
	b.Detail.Error = msg
	writeJSON(w, status, b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// handleStaanError answers a failed Staan call with the matching status.
func (s *Server) handleStaanError(w http.ResponseWriter, log *slog.Logger, err error) {
	apiErr, ok := staan.IsAPIError(err)
	if !ok {
		log.Warn("staan call failed", "error", err)
		writeError(w, http.StatusBadGateway, "search backend unavailable")
		return
	}
	log = log.With("staan_status", apiErr.StatusCode, "staan_message", apiErr.Message)
	switch {
	case apiErr.StatusCode == http.StatusBadRequest:
		log.Warn("staan rejected the request")
		writeError(w, http.StatusBadRequest, "invalid search request: "+apiErr.Message)
	case apiErr.StatusCode == http.StatusUnauthorized, apiErr.StatusCode == http.StatusForbidden,
		apiErr.StatusCode == http.StatusGone:
		log.Error("staan rejected our API key")
		writeError(w, http.StatusInternalServerError, "search backend configuration error")
	case apiErr.StatusCode == http.StatusPaymentRequired:
		log.Error("staan credits used up")
		writeError(w, 432, "search plan limit reached")
	case apiErr.StatusCode == http.StatusTooManyRequests:
		log.Warn("staan rate limit")
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded")
	default:
		log.Warn("staan error")
		writeError(w, http.StatusBadGateway, "search backend error")
	}
}

// newRequestID returns a random UUID (version 4).
func newRequestID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// seconds returns d in seconds, rounded to milliseconds.
func seconds(d time.Duration) float64 {
	return float64(d.Milliseconds()) / 1000
}
