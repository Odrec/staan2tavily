package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// The body LibreChat's tavily-search.ts sends for a main search with a country.
const libreChatSearch = `{
	"query": "uni osnabrück",
	"search_depth": "basic",
	"topic": "general",
	"max_results": 10,
	"time_range": "month",
	"country": "germany",
	"include_answer": false,
	"include_raw_content": false,
	"include_favicon": true,
	"safe_search": false
}`

func TestSearchLibreChatContract(t *testing.T) {
	env := newEnv(t, nil)
	status, _, body := env.post("/search", libreChatSearch)
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, body)
	}

	calls := env.staan.calls()
	if len(calls) != 1 {
		t.Fatalf("%d Staan calls", len(calls))
	}
	want := map[string]any{
		"q": "uni osnabrück", "market": "de-de", "count": 10.0, "offset": 0.0,
		"extra_snippets": true, "max_snippets": 5.0, "min_score": 0.1, "full_content": "markdown",
	}
	for k, v := range want {
		if calls[0][k] != v {
			t.Errorf("Staan %s = %#v, want %#v", k, calls[0][k], v)
		}
	}
	for _, k := range []string{"include_domains", "exclude_domains"} {
		if _, ok := calls[0][k]; ok {
			t.Errorf("Staan request has %s", k)
		}
	}

	// fields LibreChat reads
	if mustString(t, body, "query") != "uni osnabrück" {
		t.Errorf("query %v", body["query"])
	}
	if v, ok := body["answer"]; !ok || v != nil {
		t.Errorf("answer = %#v, want null", v)
	}
	if imgs, ok := body["images"].([]any); !ok || len(imgs) != 0 {
		t.Errorf("images = %#v, want []", body["images"])
	}
	if mustString(t, body, "request_id") != "01906c9e-0000-7000-8000-000000000001" {
		t.Errorf("request_id %v", body["request_id"])
	}
	mustNumber(t, body, "response_time")

	res := results(t, body, "results")
	if len(res) != 3 {
		t.Fatalf("%d results", len(res))
	}
	for _, r := range res {
		mustString(t, r, "title")
		mustString(t, r, "url")
		mustString(t, r, "content")
		mustNumber(t, r, "score")
		if r["raw_content"] != nil {
			t.Errorf("raw_content not requested but %#v", r["raw_content"])
		}
	}
	if got := res[0]["content"]; got != "Passage one about the university. … Passage two about studying." {
		t.Errorf("content with passages: %q", got)
	}
	if res[0]["score"] != 0.91 {
		t.Errorf("score from passages: %v", res[0]["score"])
	}
	if res[0]["published_date"] != "2024-09-10T00:00:00.000Z" || res[0]["favicon"] != "https://www.uni-osnabrueck.de/favicon.ico" {
		t.Errorf("date/favicon: %v %v", res[0]["published_date"], res[0]["favicon"])
	}
	if res[1]["content"] != "Plain snippet two" {
		t.Errorf("content without passages: %q", res[1]["content"])
	}
	if got := res[1]["score"].(float64); got < 0.66 || got > 0.67 {
		t.Errorf("positional score %v, want 1-1/3", got)
	}
	if _, ok := res[1]["published_date"]; ok {
		t.Error("published_date present although Staan had none")
	}
}

// LiteLLM sends query, max_results, include_domains (from
// search_domain_filter) and a lowercased country code; the rest passes through.
func TestSearchLiteLLMContract(t *testing.T) {
	env := newEnv(t, nil)
	status, _, body := env.postWithKey("/search", `{
		"query": "llm news",
		"max_results": 3,
		"include_domains": ["https://www.Example.com/", "docs.example.org/path/"],
		"country": "us",
		"topic": "general"
	}`, "litellm-secret")
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, body)
	}
	call := env.staan.calls()[0]
	if call["market"] != "en-us" {
		t.Errorf("market %v", call["market"])
	}
	domains, _ := json.Marshal(call["include_domains"])
	if string(domains) != `["example.com","docs.example.org/path"]` {
		t.Errorf("include_domains %s", domains)
	}
	if n := len(results(t, body, "results")); n != 3 {
		t.Errorf("%d results, want 3", n)
	}
}

func TestSearchAuth(t *testing.T) {
	env := newEnv(t, nil)
	for name, key := range map[string]string{"missing": "", "wrong": "nope"} {
		status, _, body := env.postWithKey("/search", `{"query":"x"}`, key)
		if status != http.StatusUnauthorized {
			t.Errorf("%s key: status %d", name, status)
		}
		errorOf(t, body)
	}
	// older clients send api_key in the body
	status, _, _ := env.postWithKey("/search", `{"query":"x","api_key":"`+clientKey+`"}`, "")
	if status != http.StatusOK {
		t.Errorf("api_key in body: status %d", status)
	}
	if len(env.staan.calls()) != 1 {
		t.Errorf("Staan called %d times", len(env.staan.calls()))
	}
}

func TestSearchValidation(t *testing.T) {
	env := newEnv(t, nil)
	var many []string
	for range 21 {
		many = append(many, `"d`+strings.Repeat("x", len(many)+1)+`.com"`)
	}
	for name, body := range map[string]string{
		"missing query": `{"topic":"general"}`,
		"empty query":   `{"query":"   "}`,
		"invalid json":  `{"query":`,
		"wrong type":    `{"query": 5}`,
		"too many":      `{"query":"x","include_domains":[` + strings.Join(many, ",") + `]}`,
	} {
		status, _, resp := env.post("/search", body)
		if status != http.StatusBadRequest {
			t.Errorf("%s: status %d", name, status)
			continue
		}
		errorOf(t, resp)
	}
	if n := len(env.staan.calls()); n != 0 {
		t.Errorf("Staan called %d times", n)
	}
}

func TestSearchSkipsVariants(t *testing.T) {
	env := newEnv(t, nil)
	for _, body := range []string{
		`{"query":"x","topic":"general","max_results":5,"include_images":true}`,
		`{"query":"x","topic":"news","max_results":5}`,
		`{"query":"x","topic":"finance"}`,
	} {
		status, _, resp := env.post("/search", body)
		if status != http.StatusOK || len(results(t, resp, "results")) != 0 {
			t.Errorf("%s: status %d, %v", body, status, resp)
		}
	}
	if n := len(env.staan.calls()); n != 0 {
		t.Errorf("Staan called %d times", n)
	}

	env = newEnv(t, map[string]string{"SKIP_VARIANTS": "false"})
	env.post("/search", `{"query":"x","topic":"news"}`)
	if n := len(env.staan.calls()); n != 1 {
		t.Errorf("SKIP_VARIANTS=false: Staan called %d times", n)
	}
}

func TestSearchQueryTruncation(t *testing.T) {
	env := newEnv(t, nil)
	env.post("/search", `{"query":"`+strings.Repeat("ä", 450)+`"}`)
	q := env.staan.calls()[0]["q"].(string)
	if utf8.RuneCountInString(q) != 400 || !utf8.ValidString(q) {
		t.Errorf("query has %d characters", utf8.RuneCountInString(q))
	}
}

func TestSearchMaxResults(t *testing.T) {
	env := newEnv(t, nil)
	env.staan.setHandler(generated(10))
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"query":"x","max_results":20}`, 10}, // capped at MAX_RESULTS
		{`{"query":"x","max_results":4}`, 4},
		{`{"query":"x"}`, 5},                 // Tavily default
		{`{"query":"x","max_results":0}`, 5}, // LiteLLM allows 0
	} {
		_, _, body := env.post("/search", tc.body)
		if n := len(results(t, body, "results")); n != tc.want {
			t.Errorf("%s: %d results, want %d", tc.body, n, tc.want)
		}
	}
	if n := len(env.staan.calls()); n != 4 {
		t.Errorf("Staan called %d times, want 4 (no second pages)", n)
	}

	// with MAX_RESULTS above 10, a second page is fetched
	env = newEnv(t, map[string]string{"MAX_RESULTS": "20"})
	env.staan.setHandler(generated(10))
	_, _, body := env.post("/search", `{"query":"x","max_results":15}`)
	res := results(t, body, "results")
	calls := env.staan.calls()
	if len(res) != 15 || len(calls) != 2 || calls[1]["offset"] != 10.0 {
		t.Errorf("%d results, %d calls", len(res), len(calls))
	}
	if res[14]["url"] != "https://example.com/14" {
		t.Errorf("last result %v", res[14]["url"])
	}
}

func TestSearchDomains(t *testing.T) {
	env := newEnv(t, nil)
	env.post("/search", `{"query":"x","include_domains":["a.com"],"exclude_domains":["b.com"]}`)
	call := env.staan.calls()[0]
	if _, ok := call["exclude_domains"]; ok {
		t.Error("exclude_domains sent together with include_domains")
	}
	env.post("/search", `{"query":"x","exclude_domains":["HTTP://WWW.B.com/"]}`)
	if d, _ := json.Marshal(env.staan.calls()[1]["exclude_domains"]); string(d) != `["b.com"]` {
		t.Errorf("exclude_domains %s", d)
	}
}

func TestSearchMarkets(t *testing.T) {
	tests := map[string]string{
		"germany": "de-de", "Austria": "de-de", "ch": "de-de", "france": "fr-fr",
		"united states": "en-us", "united  kingdom": "en-gb", "uk": "en-gb", "GB": "en-gb",
		"new zealand": "en-nz", "japan": "de-de", "": "de-de",
	}
	for in, want := range tests {
		if got := marketFor(in, "de-de"); got != want {
			t.Errorf("marketFor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchRawContent(t *testing.T) {
	env := newEnv(t, nil)
	for _, flag := range []string{`true`, `"markdown"`} {
		_, _, body := env.post("/search", `{"query":"x","include_raw_content":`+flag+`}`)
		res := results(t, body, "results")
		if res[0]["raw_content"] != "# Universität Osnabrück\n\nFull page text." {
			t.Errorf("%s: raw_content %#v", flag, res[0]["raw_content"])
		}
		if res[2]["raw_content"] != nil {
			t.Errorf("%s: raw_content for failed fetch %#v", flag, res[2]["raw_content"])
		}
	}
}

func TestSearchModePlain(t *testing.T) {
	env := newEnv(t, map[string]string{"STAAN_MODE": "search"})
	env.post("/search", `{"query":"x"}`)
	call := env.staan.calls()[0]
	for _, k := range []string{"extra_snippets", "max_snippets", "min_score", "full_content"} {
		if _, ok := call[k]; ok {
			t.Errorf("search mode sent %s", k)
		}
	}
}

func TestSearchStaanErrors(t *testing.T) {
	tests := []struct {
		staanStatus int
		want        int
	}{
		{400, 400}, {401, 500}, {403, 500}, {410, 500}, {402, 432}, {429, 429}, {500, 502}, {503, 502},
	}
	env := newEnv(t, nil)
	for _, tc := range tests {
		env.staan.setHandler(func(w http.ResponseWriter, _ map[string]any) {
			w.WriteHeader(tc.staanStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "boom", "statusCode": tc.staanStatus})
		})
		status, header, body := env.post("/search", `{"query":"x"}`)
		if status != tc.want {
			t.Errorf("Staan %d: status %d, want %d", tc.staanStatus, status, tc.want)
		}
		errorOf(t, body)
		if tc.want == 429 && header.Get("Retry-After") != "1" {
			t.Errorf("Retry-After %q", header.Get("Retry-After"))
		}
		if tc.staanStatus == 401 && contains(errorOf(t, body), "boom") {
			t.Error("Staan's auth message leaked to the client")
		}
	}
}

func TestSearchStaanTimeout(t *testing.T) {
	env := newEnv(t, map[string]string{"STAAN_TIMEOUT": "100ms"})
	env.staan.setHandler(func(w http.ResponseWriter, _ map[string]any) {
		time.Sleep(300 * time.Millisecond)
		w.WriteHeader(201)
	})
	status, _, body := env.post("/search", `{"query":"x"}`)
	if status != http.StatusBadGateway {
		t.Errorf("status %d", status)
	}
	errorOf(t, body)
}

func TestHealthz(t *testing.T) {
	env := newEnv(t, nil)
	resp, err := http.Get(env.url + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status %d", resp.StatusCode)
	}
	if len(env.staan.calls()) != 0 {
		t.Error("healthz called Staan")
	}
}
