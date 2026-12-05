package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/virtUOS/staan2tavily/internal/cache"
	"github.com/virtUOS/staan2tavily/internal/config"
	"github.com/virtUOS/staan2tavily/internal/fetch"
)

const (
	maxExtractURLs  = 20
	deadlineMargin  = time.Second
	minimumDeadline = time.Second
)

type extractRequest struct {
	APIKey  string          `json:"api_key"`
	URLs    json.RawMessage `json:"urls"`
	Timeout *float64        `json:"timeout"`
}

type extractResponse struct {
	Results       []extractResult `json:"results"`
	FailedResults []failedResult  `json:"failed_results"`
	ResponseTime  float64         `json:"response_time"`
	RequestID     string          `json:"request_id"`
}

type extractResult struct {
	URL        string `json:"url"`
	RawContent string `json:"raw_content"`
	Images     []any  `json:"images"`
	Favicon    string `json:"favicon,omitempty"`
}

type failedResult struct {
	URL   string `json:"url"`
	Error string `json:"error"`
}

// outcome is the result for one URL.
type outcome struct {
	content string
	favicon string
	source  string // "cache", "fetch" or "cache-fallback"
	reason  string // failure reason; empty on success
}

func (s *Server) handleExtract(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	requestID := newRequestID()
	log := s.log.With("request_id", requestID, "endpoint", "extract")
	rec := &statusRecorder{ResponseWriter: w}
	w = rec
	defer func() {
		metricRequests.Add(fmt.Sprintf("extract_%d", rec.status()), 1)
	}()

	var req extractRequest
	decodeErr := decodeBody(w, r, &req)
	client, ok := s.authenticate(r, req.APIKey)
	if !ok {
		log.Warn("authentication failed")
		writeError(w, http.StatusUnauthorized, "invalid or missing API key")
		return
	}
	log = log.With("client", client)
	if decodeErr != nil {
		writeError(w, http.StatusBadRequest, decodeErr.Error())
		return
	}
	urls, err := parseURLs(req.URLs)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	deadline := s.extractDeadline(req.Timeout)
	ctx, cancel := context.WithTimeout(r.Context(), deadline)
	defer cancel()

	outcomes := s.extractAll(ctx, urls)

	resp := extractResponse{Results: []extractResult{}, FailedResults: []failedResult{}, RequestID: requestID}
	counts := map[string]int{}
	for i, u := range urls {
		o := outcomes[i]
		if o.reason != "" {
			counts["failed_"+o.reason]++
			resp.FailedResults = append(resp.FailedResults, failedResult{URL: u, Error: o.reason})
			continue
		}
		counts[o.source]++
		resp.Results = append(resp.Results, extractResult{
			URL:        u, // exactly as requested, LibreChat matches on it
			RawContent: o.content,
			Images:     []any{},
			Favicon:    o.favicon,
		})
	}
	resp.ResponseTime = seconds(time.Since(start))

	attrs := []any{"urls", len(urls), "results", len(resp.Results), "failed", len(resp.FailedResults),
		"deadline_ms", deadline.Milliseconds(), "duration_ms", time.Since(start).Milliseconds()}
	for k, v := range counts {
		attrs = append(attrs, k, v)
	}
	log.Info("extract done", attrs...)
	writeJSON(w, http.StatusOK, resp)
}

// extractDeadline is the request's timeout minus a safety margin, capped at
// EXTRACT_TIMEOUT.
func (s *Server) extractDeadline(timeout *float64) time.Duration {
	d := s.cfg.ExtractTimeout
	if timeout != nil && *timeout > 0 {
		req := time.Duration(*timeout*float64(time.Second)) - deadlineMargin
		d = min(d, max(req, minimumDeadline))
	}
	return d
}

// extractAll handles all URLs in parallel. URLs not done when ctx ends are
// reported as timeouts.
func (s *Server) extractAll(ctx context.Context, urls []string) []outcome {
	outcomes := make([]outcome, len(urls))
	done := make(chan int, len(urls))
	sem := make(chan struct{}, s.cfg.FetchConcurrency)
	for i, u := range urls {
		go func() {
			outcomes[i] = s.extractOne(ctx, u, sem)
			done <- i
		}()
	}

	finished := make([]bool, len(urls))
	for remaining := len(urls); remaining > 0; remaining-- {
		select {
		case i := <-done:
			finished[i] = true
		case <-ctx.Done():
			// Results written after this point are not read.
			out := make([]outcome, len(urls))
			for i := range urls {
				if finished[i] {
					out[i] = outcomes[i]
				} else {
					out[i] = outcome{reason: fetch.ReasonTimeout}
				}
			}
			return out
		}
	}
	return outcomes
}

// extractOne answers from the cache if possible and fetches the page otherwise.
func (s *Server) extractOne(ctx context.Context, rawURL string, sem chan struct{}) outcome {
	log := s.log.With("host", hostOf(rawURL))
	if s.cfg.LogQueries {
		log = log.With("url", rawURL)
	}

	entry, hit := s.cache.Get(rawURL)
	if hit {
		if content := s.content(entry); content != "" {
			metricCache.Add("hit", 1)
			return outcome{content: content, favicon: entry.Favicon, source: "cache"}
		}
	}
	metricCache.Add("miss", 1)

	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return outcome{reason: fetch.ReasonTimeout}
	}

	start := time.Now()
	page, err := s.fetcher.Fetch(ctx, rawURL)
	if err != nil {
		reason := fetch.Reason(err)
		metricFetch.Add(reason, 1)
		log.Info("fetch failed", "reason", reason, "error", err, "duration_ms", time.Since(start).Milliseconds())
		// In full mode a hit with passages only is fetched; fall back to the passages.
		if hit && len(entry.Passages) > 0 {
			return outcome{content: strings.Join(entry.Passages, "\n\n"), favicon: entry.Favicon, source: "cache-fallback"}
		}
		return outcome{reason: reason}
	}
	metricFetch.Add("ok", 1)
	log.Info("fetch done", "bytes", len(page.Content), "duration_ms", time.Since(start).Milliseconds())

	if !hit {
		entry = cache.Entry{Title: page.Title}
	}
	entry.FullContent = page.Content
	s.cache.Put(rawURL, entry)
	return outcome{content: s.content(entry), favicon: entry.Favicon, source: "fetch"}
}

// content builds raw_content according to EXTRACT_CONTENT_MODE. An empty
// result means the page has to be fetched.
func (s *Server) content(e cache.Entry) string {
	passages := strings.Join(e.Passages, "\n\n")
	switch s.cfg.ExtractContentMode {
	case config.ContentFull:
		return e.FullContent
	case config.ContentRelevantFirst:
		if passages != "" && e.FullContent != "" {
			return passages + "\n\n" + e.FullContent
		}
	default: // relevant
		if passages != "" {
			return passages
		}
	}
	if passages != "" {
		return passages
	}
	return e.FullContent
}

// parseURLs accepts a single string or an array of strings.
func parseURLs(raw json.RawMessage) ([]string, error) {
	var urls []string
	var one string
	switch {
	case len(raw) == 0 || string(raw) == "null":
		return nil, fmt.Errorf("urls is required")
	case json.Unmarshal(raw, &one) == nil:
		urls = []string{one}
	case json.Unmarshal(raw, &urls) == nil:
	default:
		return nil, fmt.Errorf("urls must be a string or an array of strings")
	}
	var out []string
	for _, u := range urls {
		if strings.TrimSpace(u) != "" {
			out = append(out, u)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("urls is required")
	}
	if len(out) > maxExtractURLs {
		return nil, fmt.Errorf("at most %d urls allowed", maxExtractURLs)
	}
	return out, nil
}

func hostOf(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return u.Hostname()
}
