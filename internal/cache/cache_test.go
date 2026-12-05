package cache

import (
	"strings"
	"testing"
	"time"
)

func TestKey(t *testing.T) {
	tests := map[string]string{
		"https://Example.COM/Path/":      "https://example.com/Path",
		"HTTPS://example.com/a#section":  "https://example.com/a",
		"https://example.com/":           "https://example.com",
		"https://example.com":            "https://example.com",
		"https://example.com/a/?q=x/":    "https://example.com/a?q=x/",
		"https://example.com/a?q=1#frag": "https://example.com/a?q=1",
		"https://example.com/caf%C3%A9/": "https://example.com/caf%C3%A9",
		"not a url/#x":                   "not a url",
		" https://example.com/padded/ ":  "https://example.com/padded",
	}
	for in, want := range tests {
		if got := Key(in); got != want {
			t.Errorf("Key(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGetPut(t *testing.T) {
	c := New(time.Minute, 1<<20)
	c.Put("https://example.com/a/", Entry{Passages: []string{"p1", "p2"}, FullContent: "full"})
	e, ok := c.Get("https://EXAMPLE.com/a#top")
	if !ok || len(e.Passages) != 2 || e.FullContent != "full" {
		t.Fatalf("got %+v, %v", e, ok)
	}
	if _, ok := c.Get("https://example.com/b"); ok {
		t.Error("unexpected hit")
	}
	c.Put("https://example.com/a", Entry{FullContent: "new"})
	if e, _ := c.Get("https://example.com/a"); e.FullContent != "new" || c.Len() != 1 {
		t.Errorf("replace failed: %+v, len %d", e, c.Len())
	}
}

func TestTTL(t *testing.T) {
	now := time.Unix(1000, 0)
	c := New(time.Minute, 1<<20)
	c.now = func() time.Time { return now }
	c.Put("https://example.com/a", Entry{FullContent: "x"})
	now = now.Add(59 * time.Second)
	if _, ok := c.Get("https://example.com/a"); !ok {
		t.Error("expired too early")
	}
	now = now.Add(time.Second)
	if _, ok := c.Get("https://example.com/a"); ok {
		t.Error("not expired")
	}
	if c.Len() != 0 || c.Bytes() != 0 {
		t.Errorf("expired entry kept: len %d, bytes %d", c.Len(), c.Bytes())
	}
}

func TestSizeLimitRemovesOldest(t *testing.T) {
	big := strings.Repeat("x", 1000)
	c := New(time.Minute, 3500)
	for _, u := range []string{"https://a.example", "https://b.example", "https://c.example", "https://d.example"} {
		c.Put(u, Entry{FullContent: big})
	}
	if _, ok := c.Get("https://a.example"); ok {
		t.Error("oldest entry not removed")
	}
	if _, ok := c.Get("https://d.example"); !ok {
		t.Error("newest entry missing")
	}
	if c.Bytes() > 3500 {
		t.Errorf("size %d over limit", c.Bytes())
	}
	// an entry larger than the whole cache is not stored
	c.Put("https://huge.example", Entry{FullContent: strings.Repeat("x", 5000)})
	if _, ok := c.Get("https://huge.example"); ok {
		t.Error("oversized entry stored")
	}
}
