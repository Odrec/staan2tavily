// Package config reads the mapper configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"
)

// Extract content modes.
const (
	ContentRelevant      = "relevant"
	ContentRelevantFirst = "relevant-first"
	ContentFull          = "full"
)

// Staan modes.
const (
	ModeAI     = "ai"
	ModeSearch = "search"
)

// DefaultBlockedCIDRs are the IP ranges the local fetch never connects to.
var DefaultBlockedCIDRs = []string{
	"0.0.0.0/8",          // "this" network, includes the unspecified address
	"127.0.0.0/8",        // loopback
	"10.0.0.0/8",         // private
	"172.16.0.0/12",      // private
	"192.168.0.0/16",     // private
	"100.64.0.0/10",      // CGNAT
	"169.254.0.0/16",     // link-local, includes cloud metadata
	"224.0.0.0/4",        // multicast
	"255.255.255.255/32", // broadcast
	"::/128",             // unspecified
	"::1/128",            // loopback
	"fc00::/7",           // unique local
	"fe80::/10",          // link-local
	"ff00::/8",           // multicast
}

// DefaultUserAgent is sent by the local fetch unless FETCH_USER_AGENT is set.
const DefaultUserAgent = "staan2tavily/1.0 (+https://example.invalid/contact)"

// APIKey is one accepted client key together with a name for the logs.
type APIKey struct {
	Name string
	Key  string
}

// Config holds all settings.
type Config struct {
	ListenAddr string
	APIKeys    []APIKey

	StaanAPIKey          string
	StaanBaseURL         string
	StaanMode            string
	StaanMarket          string
	StaanMarketFromQuery bool
	StaanMaxSnippets     int
	StaanMinScore        float64
	StaanTimeout         time.Duration

	MaxResults   int
	SkipVariants bool

	ExtractContentMode string
	ExtractTimeout     time.Duration

	CacheTTL      time.Duration
	CacheMaxBytes int64

	FetchTimeout      time.Duration
	FetchMaxBytes     int64
	FetchConcurrency  int
	FetchAllowedPorts []int
	FetchBlockedCIDRs []netip.Prefix
	FetchUserAgent    string

	LogQueries bool
}

// FromEnv reads the configuration from the process environment.
func FromEnv() (*Config, error) {
	return Load(os.LookupEnv)
}

// Load reads the configuration using the given lookup function.
func Load(lookup func(string) (string, bool)) (*Config, error) {
	p := parser{lookup: lookup}
	c := &Config{
		ListenAddr: p.str("LISTEN_ADDR", ":8080"),
		APIKeys:    p.apiKeys("MAPPER_API_KEYS"),

		StaanAPIKey:          p.required("STAAN_API_KEY"),
		StaanBaseURL:         strings.TrimRight(p.str("STAAN_BASE_URL", "https://api.staan.ai"), "/"),
		StaanMode:            p.oneOf("STAAN_MODE", ModeAI, ModeAI, ModeSearch),
		StaanMarket:          strings.ToLower(p.str("STAAN_MARKET", "de-de")),
		StaanMarketFromQuery: p.boolean("STAAN_MARKET_FROM_QUERY", true),
		StaanMaxSnippets:     p.intRange("STAAN_MAX_SNIPPETS", 5, 1, 10),
		StaanMinScore:        p.float("STAAN_MIN_SCORE", 0.1),
		StaanTimeout:         p.duration("STAAN_TIMEOUT", 13*time.Second),

		MaxResults:   p.intRange("MAX_RESULTS", 10, 1, 20),
		SkipVariants: p.boolean("SKIP_VARIANTS", true),

		ExtractContentMode: p.oneOf("EXTRACT_CONTENT_MODE", ContentRelevant, ContentRelevant, ContentRelevantFirst, ContentFull),
		ExtractTimeout:     p.duration("EXTRACT_TIMEOUT", 12*time.Second),

		CacheTTL:      p.duration("CACHE_TTL", 10*time.Minute),
		CacheMaxBytes: p.int64("CACHE_MAX_BYTES", 64<<20),

		FetchTimeout:      p.duration("FETCH_TIMEOUT", 8*time.Second),
		FetchMaxBytes:     p.int64("FETCH_MAX_BYTES", 5<<20),
		FetchConcurrency:  p.intRange("FETCH_CONCURRENCY", 8, 1, 100),
		FetchAllowedPorts: p.ports("FETCH_ALLOWED_PORTS", []int{80, 443}),
		FetchBlockedCIDRs: p.cidrs("FETCH_BLOCKED_CIDRS", DefaultBlockedCIDRs),
		FetchUserAgent:    p.str("FETCH_USER_AGENT", DefaultUserAgent),

		LogQueries: p.boolean("LOG_QUERIES", false),
	}
	if len(c.APIKeys) == 0 {
		p.fail("MAPPER_API_KEYS", "is required")
	}
	if c.StaanMinScore < 0 || c.StaanMinScore > 1 {
		p.fail("STAAN_MIN_SCORE", "must be between 0 and 1")
	}
	if err := errors.Join(p.errs...); err != nil {
		return nil, err
	}
	return c, nil
}

type parser struct {
	lookup func(string) (string, bool)
	errs   []error
}

func (p *parser) fail(name, format string, args ...any) {
	p.errs = append(p.errs, fmt.Errorf("%s %s", name, fmt.Sprintf(format, args...)))
}

func (p *parser) get(name string) (string, bool) {
	v, ok := p.lookup(name)
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

func (p *parser) str(name, def string) string {
	if v, ok := p.get(name); ok {
		return v
	}
	return def
}

func (p *parser) required(name string) string {
	v, ok := p.get(name)
	if !ok {
		p.fail(name, "is required")
	}
	return v
}

func (p *parser) oneOf(name, def string, allowed ...string) string {
	v := strings.ToLower(p.str(name, def))
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	p.fail(name, "must be one of %s", strings.Join(allowed, ", "))
	return def
}

func (p *parser) intRange(name string, def, lo, hi int) int {
	v, ok := p.get(name)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		p.fail(name, "must be an integer from %d to %d", lo, hi)
		return def
	}
	return n
}

func (p *parser) int64(name string, def int64) int64 {
	v, ok := p.get(name)
	if !ok {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n <= 0 {
		p.fail(name, "must be a positive integer")
		return def
	}
	return n
}

func (p *parser) float(name string, def float64) float64 {
	v, ok := p.get(name)
	if !ok {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		p.fail(name, "must be a number")
		return def
	}
	return f
}

func (p *parser) boolean(name string, def bool) bool {
	v, ok := p.get(name)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		p.fail(name, "must be true or false")
		return def
	}
	return b
}

func (p *parser) duration(name string, def time.Duration) time.Duration {
	v, ok := p.get(name)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		p.fail(name, "must be a positive duration such as 10s")
		return def
	}
	return d
}

func (p *parser) list(name string) ([]string, bool) {
	v, ok := p.get(name)
	if !ok {
		return nil, false
	}
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out, true
}

// apiKeys parses "key1,key2" or "name1:key1,name2:key2". Keys without a name
// are called key-1, key-2, … in the logs.
func (p *parser) apiKeys(name string) []APIKey {
	items, _ := p.list(name)
	var keys []APIKey
	for i, item := range items {
		k := APIKey{Name: fmt.Sprintf("key-%d", i+1), Key: item}
		if n, key, found := strings.Cut(item, ":"); found {
			k.Name, k.Key = strings.TrimSpace(n), strings.TrimSpace(key)
		}
		if k.Name == "" || k.Key == "" {
			p.fail(name, "entry %d is empty", i+1)
			continue
		}
		keys = append(keys, k)
	}
	return keys
}

func (p *parser) ports(name string, def []int) []int {
	items, ok := p.list(name)
	if !ok {
		return def
	}
	var out []int
	for _, s := range items {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 65535 {
			p.fail(name, "contains an invalid port %q", s)
			continue
		}
		out = append(out, n)
	}
	return out
}

func (p *parser) cidrs(name string, def []string) []netip.Prefix {
	items, ok := p.list(name)
	if !ok {
		items = def
	}
	var out []netip.Prefix
	for _, s := range items {
		pfx, err := netip.ParsePrefix(s)
		if err != nil {
			p.fail(name, "contains an invalid CIDR %q", s)
			continue
		}
		out = append(out, pfx.Masked())
	}
	return out
}
