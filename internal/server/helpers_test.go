package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/virtUOS/staan2tavily/internal/cache"
	"github.com/virtUOS/staan2tavily/internal/config"
	"github.com/virtUOS/staan2tavily/internal/fetch"
	"github.com/virtUOS/staan2tavily/internal/staan"
)

const (
	clientKey = "librechat-secret"
	staanKey  = "staan-secret"
)

// fakeStaan records requests and answers with a configurable handler.
type fakeStaan struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	requests []map[string]any
	handler  func(w http.ResponseWriter, body map[string]any)
}

func newFakeStaan(t *testing.T) *fakeStaan {
	f := &fakeStaan{t: t}
	f.handler = f.fixture("staan_ai.json")
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v2/search/web" {
			t.Errorf("unexpected Staan request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+staanKey {
			t.Errorf("Staan auth header %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("Staan body: %v", err)
		}
		f.mu.Lock()
		f.requests = append(f.requests, body)
		h := f.handler
		f.mu.Unlock()
		h(w, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeStaan) fixture(name string) func(http.ResponseWriter, map[string]any) {
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		f.t.Fatal(err)
	}
	return func(w http.ResponseWriter, _ map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(data)
	}
}

// generated answers with n results per page, URLs numbered from the offset.
func generated(n int) func(http.ResponseWriter, map[string]any) {
	return func(w http.ResponseWriter, body map[string]any) {
		offset := int(body["offset"].(float64))
		var results []staan.Result
		for i := range n {
			results = append(results, staan.Result{
				Title:   fmt.Sprintf("Result %d", offset+i),
				URL:     fmt.Sprintf("https://example.com/%d", offset+i),
				Snippet: "snippet",
			})
		}
		resp := map[string]any{"search_id": "gen", "web": map[string]any{"results": results}}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func (f *fakeStaan) setHandler(h func(http.ResponseWriter, map[string]any)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.handler = h
}

func (f *fakeStaan) calls() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]map[string]any(nil), f.requests...)
}

// fakeFetcher returns configured pages and errors.
type fakeFetcher struct {
	mu    sync.Mutex
	calls []string
	pages map[string]string
	errs  map[string]error
	slow  map[string]bool // block until the context ends
}

func (f *fakeFetcher) Fetch(ctx context.Context, rawURL string) (*fetch.Page, error) {
	f.mu.Lock()
	f.calls = append(f.calls, rawURL)
	page, hasPage := f.pages[rawURL]
	err := f.errs[rawURL]
	slow := f.slow[rawURL]
	f.mu.Unlock()
	if slow {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if !hasPage {
		return nil, fmt.Errorf("%w: HTTP 404", fetch.ErrNotFound)
	}
	return &fetch.Page{URL: rawURL, Content: page}, nil
}

func (f *fakeFetcher) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type testEnv struct {
	t       *testing.T
	staan   *fakeStaan
	fetcher *fakeFetcher
	cache   *cache.Cache
	url     string
}

func newEnv(t *testing.T, extraEnv map[string]string) *testEnv {
	t.Helper()
	fs := newFakeStaan(t)
	vars := map[string]string{
		"MAPPER_API_KEYS": "librechat:" + clientKey + ",litellm:litellm-secret",
		"STAAN_API_KEY":   staanKey,
		"STAAN_BASE_URL":  fs.srv.URL,
	}
	for k, v := range extraEnv {
		vars[k] = v
	}
	cfg, err := config.Load(func(k string) (string, bool) { v, ok := vars[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	ff := &fakeFetcher{pages: map[string]string{}, errs: map[string]error{}, slow: map[string]bool{}}
	c := cache.New(cfg.CacheTTL, cfg.CacheMaxBytes)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if testing.Verbose() {
		log = slog.New(slog.NewTextHandler(os.Stderr, nil))
	}
	srv := New(cfg, staan.New(cfg.StaanBaseURL, cfg.StaanAPIKey, cfg.StaanTimeout), c, ff, log)
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return &testEnv{t: t, staan: fs, fetcher: ff, cache: c, url: hs.URL}
}

// post sends a JSON body with the LibreChat client key and returns the
// status, headers and decoded body.
func (e *testEnv) post(path, body string) (int, http.Header, map[string]any) {
	return e.postWithKey(path, body, clientKey)
}

func (e *testEnv) postWithKey(path, body, key string) (int, http.Header, map[string]any) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.url+path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	data, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(data, &out); err != nil {
		e.t.Fatalf("response is not JSON: %q", data)
	}
	return resp.StatusCode, resp.Header, out
}

// errorOf returns detail.error of a Tavily error body.
func errorOf(t *testing.T, body map[string]any) string {
	t.Helper()
	detail, ok := body["detail"].(map[string]any)
	if !ok {
		t.Fatalf("no detail in error body: %v", body)
	}
	msg, ok := detail["error"].(string)
	if !ok {
		t.Fatalf("no detail.error string: %v", body)
	}
	return msg
}

func results(t *testing.T, body map[string]any, key string) []map[string]any {
	t.Helper()
	list, ok := body[key].([]any)
	if !ok {
		t.Fatalf("%s is not an array: %v", key, body[key])
	}
	var out []map[string]any
	for _, item := range list {
		out = append(out, item.(map[string]any))
	}
	return out
}

func mustString(t *testing.T, m map[string]any, key string) string {
	t.Helper()
	s, ok := m[key].(string)
	if !ok {
		t.Fatalf("%s is not a string: %#v", key, m[key])
	}
	return s
}

func mustNumber(t *testing.T, m map[string]any, key string) float64 {
	t.Helper()
	n, ok := m[key].(float64)
	if !ok {
		t.Fatalf("%s is not a number: %#v", key, m[key])
	}
	return n
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func cacheEntryWithPassages(p ...string) cache.Entry {
	return cache.Entry{Passages: p}
}

func newEnvConfig(t *testing.T) *config.Config {
	t.Helper()
	vars := map[string]string{"MAPPER_API_KEYS": "k", "STAAN_API_KEY": "s"}
	cfg, err := config.Load(func(k string) (string, bool) { v, ok := vars[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
