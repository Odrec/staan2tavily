// Command staan-eval runs a list of queries against Staan and reports how
// often passages and full content come back, how fast Staan answers, and how
// often /extract would need a local fetch. It writes per-query Markdown files
// for judging passage quality by hand.
//
// Every query costs Staan credits once per mode. Without -confirm the tool
// only prints how many calls it would make.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/virtUOS/staan2tavily/internal/config"
	"github.com/virtUOS/staan2tavily/internal/fetch"
	"github.com/virtUOS/staan2tavily/internal/staan"
)

type options struct {
	queries     string
	modes       []string
	market      string
	maxSnippets int
	minScore    float64
	top         int
	out         string
	localFetch  bool
	confirm     bool
	timeout     time.Duration
}

// record is one line of results.jsonl.
type record struct {
	Query           string        `json:"query"`
	Mode            string        `json:"mode"`
	SearchID        string        `json:"search_id,omitempty"`
	Error           string        `json:"error,omitempty"`
	LatencyMS       int64         `json:"latency_ms"`
	Results         int           `json:"results"`
	WithPassages    int           `json:"with_passages"`
	WithFullContent int           `json:"with_full_content"`
	TopN            int           `json:"top_n"`
	TopNCached      int           `json:"top_n_cached"` // /extract would answer from the cache
	Fetches         []fetchRecord `json:"fetches,omitempty"`
}

type fetchRecord struct {
	URL       string `json:"url"`
	Outcome   string `json:"outcome"`
	LatencyMS int64  `json:"latency_ms"`
	Bytes     int    `json:"bytes,omitempty"`
}

func main() {
	var o options
	var modes string
	flag.StringVar(&o.queries, "queries", "eval/queries.txt", "file with one query per line (# starts a comment)")
	flag.StringVar(&modes, "modes", "ai", "comma-separated Staan modes to compare: ai, search")
	flag.StringVar(&o.market, "market", "de-de", "Staan market")
	flag.IntVar(&o.maxSnippets, "max-snippets", 5, "passages per result (1 to 10)")
	flag.Float64Var(&o.minScore, "min-score", 0.1, "minimum passage score")
	flag.IntVar(&o.top, "top", 5, "results /extract would be asked for (LibreChat: 5)")
	flag.StringVar(&o.out, "out", "eval-results", "output directory")
	flag.BoolVar(&o.localFetch, "fetch", true, "fetch top results without Staan content locally, as /extract would")
	flag.BoolVar(&o.confirm, "confirm", false, "actually call Staan (costs credits)")
	flag.DurationVar(&o.timeout, "timeout", 15*time.Second, "timeout per Staan call")
	flag.Parse()
	o.modes = strings.Split(modes, ",")

	if err := run(o); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(o options) error {
	for _, m := range o.modes {
		if m != config.ModeAI && m != config.ModeSearch {
			return fmt.Errorf("unknown mode %q", m)
		}
	}
	queries, err := readQueries(o.queries)
	if err != nil {
		return err
	}
	calls := len(queries) * len(o.modes)
	if !o.confirm {
		fmt.Printf("%d queries × %d modes = %d Staan calls. Run again with -confirm to spend the credits.\n",
			len(queries), len(o.modes), calls)
		return nil
	}
	apiKey := os.Getenv("STAAN_API_KEY")
	if apiKey == "" {
		return fmt.Errorf("STAAN_API_KEY is not set")
	}
	baseURL := strings.TrimRight(os.Getenv("STAAN_BASE_URL"), "/")
	if baseURL == "" {
		baseURL = "https://api.staan.ai"
	}
	client := staan.New(baseURL, apiKey, o.timeout)

	var fetcher *fetch.Fetcher
	if o.localFetch {
		cfg, err := config.Load(func(k string) (string, bool) {
			switch k {
			case "MAPPER_API_KEYS", "STAAN_API_KEY":
				return "unused", true
			}
			return os.LookupEnv(k)
		})
		if err != nil {
			return err
		}
		fetcher = fetch.New(fetch.Options{
			Timeout: cfg.FetchTimeout, MaxBytes: cfg.FetchMaxBytes, AllowedPorts: cfg.FetchAllowedPorts,
			BlockedCIDRs: cfg.FetchBlockedCIDRs, UserAgent: cfg.FetchUserAgent,
		})
	}

	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return err
	}
	jsonl, err := os.Create(filepath.Join(o.out, "results.jsonl"))
	if err != nil {
		return err
	}
	defer jsonl.Close()
	enc := json.NewEncoder(jsonl)
	enc.SetEscapeHTML(false)

	var records []record
	for i, q := range queries {
		var md strings.Builder
		fmt.Fprintf(&md, "# %s\n\n", q)
		for _, mode := range o.modes {
			fmt.Fprintf(os.Stderr, "[%d/%d] %s: %s\n", i+1, len(queries), mode, q)
			rec, resp := searchOne(client, o, q, mode)
			if resp != nil && mode == config.ModeAI && fetcher != nil {
				rec.Fetches = fetchMisses(fetcher, resp, o.top)
			}
			records = append(records, rec)
			if err := enc.Encode(rec); err != nil {
				return err
			}
			writeMarkdown(&md, mode, rec, resp, o.top)
		}
		name := filepath.Join(o.out, fmt.Sprintf("%02d.md", i+1))
		if err := os.WriteFile(name, []byte(md.String()), 0o644); err != nil {
			return err
		}
	}
	printSummary(records, o)
	fmt.Printf("\nDetails: %s\n", o.out)
	return nil
}

func readQueries(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s contains no queries", path)
	}
	return out, sc.Err()
}

func searchOne(client *staan.Client, o options, q, mode string) (record, *staan.SearchResponse) {
	req := &staan.SearchRequest{Q: q, Market: o.market, Count: staan.PageSize}
	if mode == config.ModeAI {
		minScore := o.minScore
		req.ExtraSnippets, req.MaxSnippets, req.MinScore, req.FullContent = true, o.maxSnippets, &minScore, "markdown"
	}
	rec := record{Query: q, Mode: mode}
	start := time.Now()
	resp, err := client.Search(context.Background(), req)
	rec.LatencyMS = time.Since(start).Milliseconds()
	if err != nil {
		rec.Error = err.Error()
		return rec, nil
	}
	rec.SearchID = resp.SearchID
	rec.Results = len(resp.Web.Results)
	for i, r := range resp.Web.Results {
		hasPassages, hasFull := len(r.Passages()) > 0, r.FullText() != ""
		if hasPassages {
			rec.WithPassages++
		}
		if hasFull {
			rec.WithFullContent++
		}
		if i < o.top {
			rec.TopN++
			if hasPassages || hasFull {
				rec.TopNCached++
			}
		}
	}
	return rec, resp
}

func fetchMisses(f *fetch.Fetcher, resp *staan.SearchResponse, top int) []fetchRecord {
	var out []fetchRecord
	for i, r := range resp.Web.Results {
		if i >= top {
			break
		}
		if len(r.Passages()) > 0 || r.FullText() != "" {
			continue
		}
		start := time.Now()
		page, err := f.Fetch(context.Background(), r.URL)
		fr := fetchRecord{URL: r.URL, LatencyMS: time.Since(start).Milliseconds(), Outcome: "ok"}
		if err != nil {
			fr.Outcome = fetch.Reason(err)
		} else {
			fr.Bytes = len(page.Content)
		}
		out = append(out, fr)
	}
	return out
}

func writeMarkdown(md *strings.Builder, mode string, rec record, resp *staan.SearchResponse, top int) {
	fmt.Fprintf(md, "## Mode %s (%d ms)\n\n", mode, rec.LatencyMS)
	if resp == nil {
		fmt.Fprintf(md, "Error: %s\n\n", rec.Error)
		return
	}
	for i, r := range resp.Web.Results {
		if i >= top {
			break
		}
		fmt.Fprintf(md, "### %d. %s\n\n<%s>\n\n**Snippet:** %s\n\n", i+1, r.Title, r.URL, r.Snippet)
		if mode != config.ModeAI {
			continue
		}
		if len(r.ExtraSnippets) == 0 {
			md.WriteString("**Passages:** none\n\n")
		}
		for _, s := range r.ExtraSnippets {
			fmt.Fprintf(md, "- (%.2f) %s\n", s.Score, oneLine(s.Chunk))
		}
		full := r.FullText()
		fmt.Fprintf(md, "\n**Full content:** %d characters\n\n", len(full))
		if full != "" {
			fmt.Fprintf(md, "<details><summary>Beginning</summary>\n\n```\n%s\n```\n</details>\n\n", truncate(full, 1500))
		}
	}
}

func printSummary(records []record, o options) {
	for _, mode := range o.modes {
		var lat, fetchLat []int64
		var errs, results, passages, full, topN, topCached, fetches, fetchOK int
		outcomes := map[string]int{}
		for _, r := range records {
			if r.Mode != mode {
				continue
			}
			if r.Error != "" {
				errs++
				continue
			}
			lat = append(lat, r.LatencyMS)
			results += r.Results
			passages += r.WithPassages
			full += r.WithFullContent
			topN += r.TopN
			topCached += r.TopNCached
			for _, f := range r.Fetches {
				fetches++
				outcomes[f.Outcome]++
				fetchLat = append(fetchLat, f.LatencyMS)
				if f.Outcome == "ok" {
					fetchOK++
				}
			}
		}
		fmt.Printf("\n== Mode %s: %d queries, %d errors\n", mode, len(lat)+errs, errs)
		fmt.Printf("Staan latency     p50 %d ms, p95 %d ms\n", percentile(lat, 50), percentile(lat, 95))
		fmt.Printf("Results           %d\n", results)
		if mode == config.ModeAI {
			fmt.Printf("With passages     %s\n", ratio(passages, results))
			fmt.Printf("With full content %s\n", ratio(full, results))
			fmt.Printf("Top %d from cache  %s (expected /extract cache hit rate)\n", o.top, ratio(topCached, topN))
			if fetches > 0 {
				fmt.Printf("Local fetches     %d, ok %s, p50 %d ms, p95 %d ms, outcomes %v\n",
					fetches, ratio(fetchOK, fetches), percentile(fetchLat, 50), percentile(fetchLat, 95), outcomes)
			}
		}
	}
}

func percentile(v []int64, p int) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	i := (len(s)*p + 99) / 100 // nearest rank
	return s[max(0, min(i, len(s))-1)]
}

func ratio(a, b int) string {
	if b == 0 {
		return "-"
	}
	return fmt.Sprintf("%d/%d (%.0f%%)", a, b, 100*float64(a)/float64(b))
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " …"
}
