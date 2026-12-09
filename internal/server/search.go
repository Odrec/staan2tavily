package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/virtUOS/staan2tavily/internal/cache"
	"github.com/virtUOS/staan2tavily/internal/config"
	"github.com/virtUOS/staan2tavily/internal/staan"
)

const (
	maxQueryRunes   = 400
	maxDomains      = 20
	defaultMaxCount = 5 // Tavily's default for max_results
	passageJoiner   = " … "
)

type searchRequest struct {
	APIKey            string          `json:"api_key"`
	Query             string          `json:"query"`
	Topic             string          `json:"topic"`
	MaxResults        *float64        `json:"max_results"`
	IncludeImages     bool            `json:"include_images"`
	IncludeRawContent json.RawMessage `json:"include_raw_content"`
	Country           string          `json:"country"`
	IncludeDomains    []string        `json:"include_domains"`
	ExcludeDomains    []string        `json:"exclude_domains"`
}

type searchResponse struct {
	Query        string         `json:"query"`
	Answer       *string        `json:"answer"`
	Images       []any          `json:"images"`
	Results      []searchResult `json:"results"`
	ResponseTime float64        `json:"response_time"`
	RequestID    string         `json:"request_id"`
}

type searchResult struct {
	Title         string  `json:"title"`
	URL           string  `json:"url"`
	Content       string  `json:"content"`
	Score         float64 `json:"score"`
	RawContent    *string `json:"raw_content"`
	PublishedDate string  `json:"published_date,omitempty"`
	Favicon       string  `json:"favicon,omitempty"`
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	requestID := newRequestID()
	log := s.log.With("request_id", requestID, "endpoint", "search")
	rec := &statusRecorder{ResponseWriter: w}
	w = rec
	defer func() {
		metricRequests.Add(fmt.Sprintf("search_%d", rec.status()), 1)
	}()

	var req searchRequest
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
	query := strings.TrimSpace(req.Query)
	if query == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	if s.cfg.LogQueries {
		log = log.With("query", query)
	}

	resp := searchResponse{Query: req.Query, Images: []any{}, Results: []searchResult{}, RequestID: requestID}

	// LibreChat sends image and news searches alongside the main one.
	// Staan has neither, and each would be a second billed call.
	topic := strings.ToLower(strings.TrimSpace(req.Topic))
	if s.cfg.SkipVariants && (req.IncludeImages || (topic != "" && topic != "general")) {
		metricSkippedVariants.Add(1)
		log.Info("variant request skipped", "topic", topic, "include_images", req.IncludeImages)
		resp.ResponseTime = seconds(time.Since(start))
		writeJSON(w, http.StatusOK, resp)
		return
	}

	include, err := normaliseDomains(req.IncludeDomains)
	if err != nil {
		writeError(w, http.StatusBadRequest, "include_domains: "+err.Error())
		return
	}
	exclude, err := normaliseDomains(req.ExcludeDomains)
	if err != nil {
		writeError(w, http.StatusBadRequest, "exclude_domains: "+err.Error())
		return
	}
	if len(include) > 0 && len(exclude) > 0 {
		log.Warn("both include_domains and exclude_domains given, using include_domains")
		exclude = nil
	}

	limit := s.maxResults(req.MaxResults)
	sreq := s.staanRequest(query, searchMarket(req.Country, query, s.cfg.StaanMarket, s.cfg.StaanMarketFromQuery))
	sreq.IncludeDomains, sreq.ExcludeDomains = include, exclude

	searchID, results, err := s.searchPages(r, sreq, limit)
	if err != nil {
		s.handleStaanError(w, log, err)
		return
	}
	if len(results) > limit {
		results = results[:limit]
	}

	withRaw := wantsRawContent(req.IncludeRawContent)
	passages := 0
	for i := range results {
		res := &results[i]
		p := res.Passages()
		if len(p) > 0 {
			passages++
		}
		s.store(res, p)
		resp.Results = append(resp.Results, buildResult(res, p, i, len(results), withRaw))
	}
	if searchID != "" {
		resp.RequestID = searchID
	}
	resp.ResponseTime = seconds(time.Since(start))
	log.Info("search done",
		"staan_search_id", searchID,
		"market", sreq.Market,
		"results", len(resp.Results),
		"results_with_passages", passages,
		"duration_ms", time.Since(start).Milliseconds())
	writeJSON(w, http.StatusOK, resp)
}

// searchPages calls Staan once, or twice if more than one page is wanted.
func (s *Server) searchPages(r *http.Request, sreq *staan.SearchRequest, limit int) (string, []staan.Result, error) {
	first, err := s.callStaan(r, sreq)
	if err != nil {
		return "", nil, err
	}
	results := first.Web.Results
	if limit > staan.PageSize && len(results) >= staan.PageSize {
		next := *sreq
		next.Offset = staan.PageSize
		second, err := s.callStaan(r, &next)
		if err != nil {
			// the first page is still useful
			s.log.Warn("second staan page failed", "error", err)
		} else {
			results = append(results, second.Web.Results...)
		}
	}
	return first.SearchID, results, nil
}

func (s *Server) callStaan(r *http.Request, sreq *staan.SearchRequest) (*staan.SearchResponse, error) {
	resp, err := s.staan.Search(r.Context(), sreq)
	outcome := "error"
	if err == nil {
		outcome = "ok"
	} else if apiErr, ok := staan.IsAPIError(err); ok {
		outcome = fmt.Sprint(apiErr.StatusCode)
	}
	metricStaanCalls.Add(s.cfg.StaanMode+"_"+outcome, 1)
	return resp, err
}

func (s *Server) staanRequest(query, market string) *staan.SearchRequest {
	req := &staan.SearchRequest{
		Q:      truncateRunes(query, maxQueryRunes),
		Market: market,
		Count:  staan.PageSize,
		Offset: 0,
	}
	if s.cfg.StaanMode == config.ModeAI {
		minScore := s.cfg.StaanMinScore
		req.ExtraSnippets = true
		req.MaxSnippets = s.cfg.StaanMaxSnippets
		req.MinScore = &minScore
		req.FullContent = "markdown"
	}
	return req
}

func (s *Server) maxResults(v *float64) int {
	n := defaultMaxCount
	if v != nil && *v >= 1 {
		n = int(min(*v, 1000))
	}
	return max(1, min(n, s.cfg.MaxResults))
}

// store puts a result into the cache if it carries anything /extract can use.
func (s *Server) store(res *staan.Result, passages []string) {
	full := res.FullText()
	if len(passages) == 0 && full == "" {
		return
	}
	s.cache.Put(res.URL, cache.Entry{
		Passages:      passages,
		FullContent:   full,
		Title:         res.Title,
		PublishedDate: res.PublishedDate,
		Favicon:       res.FaviconURL,
	})
}

func buildResult(res *staan.Result, passages []string, i, n int, withRaw bool) searchResult {
	out := searchResult{
		Title:         res.Title,
		URL:           res.URL,
		Content:       res.Snippet,
		Score:         1 - float64(i)/float64(n),
		PublishedDate: res.PublishedDate,
		Favicon:       res.FaviconURL,
	}
	if len(passages) > 0 {
		out.Content = strings.Join(passages, passageJoiner)
		best := 0.0
		for _, sn := range res.ExtraSnippets {
			best = max(best, sn.Score)
		}
		out.Score = best
	}
	if full := res.FullText(); withRaw && full != "" {
		out.RawContent = &full
	}
	return out
}

// wantsRawContent accepts true, "markdown" and "text" (newer Tavily clients).
func wantsRawContent(raw json.RawMessage) bool {
	var b bool
	if json.Unmarshal(raw, &b) == nil {
		return b
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		s = strings.ToLower(strings.TrimSpace(s))
		return s != "" && s != "false" && s != "none"
	}
	return false
}

// normaliseDomains lowercases, strips scheme and "www.", keeps paths, drops
// empty entries and duplicates.
func normaliseDomains(in []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, d := range in {
		d = strings.ToLower(strings.TrimSpace(d))
		if i := strings.Index(d, "://"); i >= 0 {
			d = d[i+3:]
		}
		d = strings.TrimPrefix(d, "www.")
		d = strings.TrimRight(d, "/")
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	if len(out) > maxDomains {
		return nil, fmt.Errorf("at most %d entries allowed", maxDomains)
	}
	return out, nil
}

// truncateRunes cuts s to at most n characters.
func truncateRunes(s string, n int) string {
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}

// statusRecorder remembers the status code for the request counter.
type statusRecorder struct {
	http.ResponseWriter
	code int
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.code == 0 {
		r.code = code
	}
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) status() int {
	if r.code == 0 {
		return http.StatusOK
	}
	return r.code
}
