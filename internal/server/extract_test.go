package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/virtUOS/staan2tavily/internal/fetch"
)

// libreChatExtract is the body tavily-scraper.ts sends, with the timeout
// from scraperTimeout (15000 ms) in seconds.
func libreChatExtract(urls ...string) string {
	return fmt.Sprintf(`{"urls":["%s"],"extract_depth":"basic","include_images":false,"timeout":15,"include_favicon":true}`,
		strings.Join(urls, `","`))
}

const (
	urlPassages = "https://www.uni-osnabrueck.de/"
	urlFullOnly = "https://example.com/full"
	urlFailed   = "https://example.org/failed"
)

func searchFirst(t *testing.T, env *testEnv) {
	t.Helper()
	if status, _, body := env.post("/search", `{"query":"uni"}`); status != http.StatusOK {
		t.Fatalf("search: %d %v", status, body)
	}
}

func byURL(t *testing.T, body map[string]any) map[string]map[string]any {
	out := map[string]map[string]any{}
	for _, r := range results(t, body, "results") {
		out[mustString(t, r, "url")] = r
	}
	return out
}

func TestExtractLibreChatContract(t *testing.T) {
	env := newEnv(t, nil)
	searchFirst(t, env)
	env.fetcher.pages[urlFailed] = "# Fetched locally"
	env.fetcher.errs["https://blocked.example/"] = fmt.Errorf("%w: address 10.0.0.1", fetch.ErrBlocked)

	status, _, body := env.post("/extract", libreChatExtract(urlPassages, urlFullOnly, urlFailed, "https://blocked.example/"))
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, body)
	}
	mustNumber(t, body, "response_time")
	mustString(t, body, "request_id")

	res := results(t, body, "results")
	if len(res) != 3 {
		t.Fatalf("%d results: %v", len(res), body)
	}
	for _, r := range res {
		mustString(t, r, "url")
		mustString(t, r, "raw_content")
		if imgs, ok := r["images"].([]any); !ok || len(imgs) != 0 {
			t.Errorf("images %#v", r["images"])
		}
		// LibreChat treats a result with an error field as failed
		if _, ok := r["error"]; ok {
			t.Errorf("result has error field: %v", r)
		}
	}
	got := byURL(t, body)
	if got[urlPassages]["raw_content"] != "Passage one about the university.\n\nPassage two about studying." {
		t.Errorf("relevant content %q", got[urlPassages]["raw_content"])
	}
	if got[urlPassages]["favicon"] != "https://www.uni-osnabrueck.de/favicon.ico" {
		t.Errorf("favicon %v", got[urlPassages]["favicon"])
	}
	if got[urlFullOnly]["raw_content"] != "# Full only\n\nNo passage reached min_score." {
		t.Errorf("full-only content %q", got[urlFullOnly]["raw_content"])
	}
	if got[urlFailed]["raw_content"] != "# Fetched locally" {
		t.Errorf("fetched content %q", got[urlFailed]["raw_content"])
	}

	failed := results(t, body, "failed_results")
	if len(failed) != 1 || failed[0]["url"] != "https://blocked.example/" || failed[0]["error"] != "blocked" {
		t.Errorf("failed_results %v", failed)
	}
	// only the URL without cached content was fetched (plus the blocked one)
	if n := env.fetcher.callCount(); n != 2 {
		t.Errorf("%d fetches, want 2", n)
	}

	// the fetched page is cached now
	env.post("/extract", libreChatExtract(urlFailed))
	if n := env.fetcher.callCount(); n != 2 {
		t.Errorf("fetched again although cached: %d fetches", n)
	}
}

func TestExtractURLEcho(t *testing.T) {
	env := newEnv(t, nil)
	searchFirst(t, env)
	variants := []string{
		"https://www.uni-osnabrueck.de",
		"https://www.uni-osnabrueck.de/#studium",
		"HTTPS://WWW.UNI-OSNABRUECK.DE/",
		"https://example.com/full/",
	}
	_, _, body := env.post("/extract", libreChatExtract(variants...))
	got := byURL(t, body)
	for _, u := range variants {
		if _, ok := got[u]; !ok {
			t.Errorf("result for %q missing; got %v", u, body)
		}
	}
	if env.fetcher.callCount() != 0 {
		t.Errorf("fetched %v", env.fetcher.calls)
	}
}

func TestExtractContentModes(t *testing.T) {
	passages := "Passage one about the university.\n\nPassage two about studying."
	full := "# Universität Osnabrück\n\nFull page text."
	for mode, want := range map[string]string{
		"relevant":       passages,
		"relevant-first": passages + "\n\n" + full,
		"full":           full,
	} {
		env := newEnv(t, map[string]string{"EXTRACT_CONTENT_MODE": mode})
		searchFirst(t, env)
		_, _, body := env.post("/extract", libreChatExtract(urlPassages, urlFullOnly))
		got := byURL(t, body)
		if got[urlPassages]["raw_content"] != want {
			t.Errorf("%s: %q", mode, got[urlPassages]["raw_content"])
		}
		if got[urlFullOnly]["raw_content"] != "# Full only\n\nNo passage reached min_score." {
			t.Errorf("%s, full only: %q", mode, got[urlFullOnly]["raw_content"])
		}
	}
}

func TestExtractFullModeFallsBackToPassages(t *testing.T) {
	env := newEnv(t, map[string]string{"EXTRACT_CONTENT_MODE": "full"})
	env.cache.Put("https://example.net/p", cacheEntryWithPassages("only a passage"))
	env.fetcher.errs["https://example.net/p"] = fmt.Errorf("%w", fetch.ErrUnsupported)
	_, _, body := env.post("/extract", libreChatExtract("https://example.net/p"))
	if got := byURL(t, body)["https://example.net/p"]; got == nil || got["raw_content"] != "only a passage" {
		t.Errorf("got %v", body)
	}
	if env.fetcher.callCount() != 1 {
		t.Error("full mode did not try to fetch the full page")
	}
}

func TestExtractDeadline(t *testing.T) {
	env := newEnv(t, map[string]string{"EXTRACT_TIMEOUT": "300ms"})
	env.fetcher.slow["https://slow.example/"] = true
	env.fetcher.pages["https://fast.example/"] = "fast"
	start := time.Now()
	status, _, body := env.post("/extract", `{"urls":["https://slow.example/","https://fast.example/"]}`)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("took %v", elapsed)
	}
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	failed := results(t, body, "failed_results")
	if len(failed) != 1 || failed[0]["url"] != "https://slow.example/" || failed[0]["error"] != "timeout" {
		t.Errorf("failed_results %v", failed)
	}
	if got := byURL(t, body)["https://fast.example/"]; got == nil || got["raw_content"] != "fast" {
		t.Errorf("results %v", body["results"])
	}
}

func TestExtractDeadlineCalculation(t *testing.T) {
	s := &Server{cfg: newEnvConfig(t)}
	f := func(v float64) *float64 { return &v }
	for _, tc := range []struct {
		timeout *float64
		want    time.Duration
	}{
		{nil, 12 * time.Second},
		{f(15), 12 * time.Second},
		{f(5), 4 * time.Second},
		{f(1.5), time.Second},
		{f(1), time.Second},
		{f(0), 12 * time.Second},
	} {
		if got := s.extractDeadline(tc.timeout); got != tc.want {
			t.Errorf("timeout %v: %v, want %v", tc.timeout, got, tc.want)
		}
	}
}

func TestExtractValidation(t *testing.T) {
	env := newEnv(t, nil)
	var many []string
	for i := range 21 {
		many = append(many, fmt.Sprintf("https://example.com/%d", i))
	}
	for name, body := range map[string]string{
		"missing":  `{"extract_depth":"basic"}`,
		"empty":    `{"urls":[]}`,
		"wrong":    `{"urls":5}`,
		"too many": `{"urls":["` + strings.Join(many, `","`) + `"]}`,
	} {
		status, _, resp := env.post("/extract", body)
		if status != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, status)
			continue
		}
		errorOf(t, resp)
	}
	status, _, _ := env.postWithKey("/extract", `{"urls":["https://a.example"]}`, "wrong")
	if status != http.StatusUnauthorized {
		t.Errorf("wrong key: status %d", status)
	}

	// a single string is accepted
	env.fetcher.pages["https://one.example/"] = "one"
	status, _, body := env.post("/extract", `{"urls":"https://one.example/"}`)
	if status != http.StatusOK || len(results(t, body, "results")) != 1 {
		t.Errorf("single url: %d %v", status, body)
	}
}

func TestExtractNotFound(t *testing.T) {
	env := newEnv(t, nil)
	_, _, body := env.post("/extract", libreChatExtract("https://missing.example/page"))
	failed := results(t, body, "failed_results")
	if len(failed) != 1 || failed[0]["error"] != "not_found" {
		t.Errorf("failed_results %v", failed)
	}
}
