package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(map[string]string{"MAPPER_API_KEYS": "abc", "STAAN_API_KEY": "s"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.ListenAddr != ":8080" || c.StaanMode != ModeAI || c.StaanMarket != "de-de" || !c.StaanMarketFromQuery ||
		c.StaanMaxSnippets != 5 || c.StaanMinScore != 0.1 || c.StaanTimeout != 13*time.Second || c.MaxResults != 10 || !c.SkipVariants ||
		c.ExtractContentMode != ContentRelevant || c.ExtractTimeout != 12*time.Second ||
		c.CacheTTL != 10*time.Minute || c.CacheMaxBytes != 64<<20 || c.FetchMaxBytes != 5<<20 ||
		c.FetchConcurrency != 8 || len(c.FetchAllowedPorts) != 2 || c.LogQueries {
		t.Errorf("unexpected defaults: %+v", c)
	}
	if len(c.FetchBlockedCIDRs) != len(DefaultBlockedCIDRs) {
		t.Errorf("blocked CIDRs: %v", c.FetchBlockedCIDRs)
	}
	if c.APIKeys[0] != (APIKey{Name: "key-1", Key: "abc"}) {
		t.Errorf("key: %+v", c.APIKeys[0])
	}
}

func TestNamedKeys(t *testing.T) {
	c, err := Load(env(map[string]string{"MAPPER_API_KEYS": "librechat:k1, litellm:k2 ,k3", "STAAN_API_KEY": "s"}))
	if err != nil {
		t.Fatal(err)
	}
	want := []APIKey{{"librechat", "k1"}, {"litellm", "k2"}, {"key-3", "k3"}}
	for i, k := range want {
		if c.APIKeys[i] != k {
			t.Errorf("key %d: got %+v, want %+v", i, c.APIKeys[i], k)
		}
	}
}

func TestErrors(t *testing.T) {
	_, err := Load(env(map[string]string{
		"STAAN_MODE":           "fancy",
		"STAAN_MAX_SNIPPETS":   "11",
		"EXTRACT_CONTENT_MODE": "all",
		"CACHE_TTL":            "soon",
		"FETCH_BLOCKED_CIDRS":  "10.0.0.0/8,nope",
	}))
	if err == nil {
		t.Fatal("expected error")
	}
	for _, name := range []string{"MAPPER_API_KEYS", "STAAN_API_KEY", "STAAN_MODE", "STAAN_MAX_SNIPPETS",
		"EXTRACT_CONTENT_MODE", "CACHE_TTL", "FETCH_BLOCKED_CIDRS"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not mention %s: %v", name, err)
		}
	}
}
