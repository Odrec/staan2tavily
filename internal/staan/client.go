// Package staan is a minimal client for the Staan web search API.
package staan

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// PageSize is the only result count Staan accepts.
const PageSize = 10

// SearchRequest is the body of POST /v2/search/web.
type SearchRequest struct {
	Q              string   `json:"q"`
	Market         string   `json:"market"`
	Count          int      `json:"count"`
	Offset         int      `json:"offset"`
	ExtraSnippets  bool     `json:"extra_snippets,omitempty"`
	MaxSnippets    int      `json:"max_snippets,omitempty"`
	MinScore       *float64 `json:"min_score,omitempty"`
	FullContent    string   `json:"full_content,omitempty"`
	IncludeDomains []string `json:"include_domains,omitempty"`
	ExcludeDomains []string `json:"exclude_domains,omitempty"`
}

// SearchResponse holds the fields of Staan's answer the mapper uses.
type SearchResponse struct {
	SearchID string `json:"search_id"`
	Web      struct {
		Results []Result `json:"results"`
	} `json:"web"`
}

// Result is one web result.
type Result struct {
	Title         string       `json:"title"`
	URL           string       `json:"url"`
	Snippet       string       `json:"snippet"`
	PublishedDate string       `json:"published_date,omitempty"`
	FaviconURL    string       `json:"favicon_url,omitempty"`
	ExtraSnippets []Snippet    `json:"extra_snippets,omitempty"`
	FullContent   *FullContent `json:"full_content,omitempty"`
}

// Snippet is a query-relevant passage.
type Snippet struct {
	Chunk string  `json:"chunk"`
	Score float64 `json:"score"`
}

// FullContent is the full page as fetched by Staan.
type FullContent struct {
	Text   string `json:"text"`
	Format string `json:"format"`
	Length int    `json:"length"`
}

// Passages returns the non-empty passage texts in order.
func (r *Result) Passages() []string {
	var out []string
	for _, s := range r.ExtraSnippets {
		if s.Chunk != "" {
			out = append(out, s.Chunk)
		}
	}
	return out
}

// FullText returns the full page text, or "" if Staan could not fetch it.
func (r *Result) FullText() string {
	if r.FullContent == nil || r.FullContent.Length == 0 {
		return ""
	}
	return r.FullContent.Text
}

// APIError is an error answer from Staan.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("staan: HTTP %d: %s", e.StatusCode, e.Message)
}

// Client talks to Staan.
type Client struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
}

// New returns a client with the given timeout per call.
func New(baseURL, apiKey string, timeout time.Duration) *Client {
	return &Client{
		BaseURL: baseURL,
		APIKey:  apiKey,
		HTTP:    &http.Client{Timeout: timeout},
	}
}

const maxResponseBytes = 32 << 20

// Search runs a web search. Errors from Staan are returned as *APIError;
// anything else is a transport problem.
func (c *Client) Search(ctx context.Context, req *SearchRequest) (*SearchResponse, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v2/search/web", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Authorization", "Bearer "+c.APIKey)
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Accept", "application/json")

	resp, err := c.HTTP.Do(hreq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("staan: reading response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		apiErr := &APIError{StatusCode: resp.StatusCode}
		var e struct {
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(data, &e) == nil && len(e.Message) > 0 {
			// message is usually a string, sometimes a list of validation errors
			var s string
			if json.Unmarshal(e.Message, &s) == nil {
				apiErr.Message = s
			} else {
				apiErr.Message = string(e.Message)
			}
		}
		if apiErr.Message == "" {
			apiErr.Message = http.StatusText(resp.StatusCode)
		}
		return nil, apiErr
	}

	var out SearchResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("staan: decoding response: %w", err)
	}
	return &out, nil
}

// IsAPIError reports whether err is an error answer from Staan and returns it.
func IsAPIError(err error) (*APIError, bool) {
	var e *APIError
	ok := errors.As(err, &e)
	return e, ok
}
