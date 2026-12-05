// Package cache keeps search results and fetched pages in memory for a short
// time, keyed by normalised URL, so /extract can answer without a fetch.
package cache

import (
	"container/list"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Entry is what the cache stores per URL.
type Entry struct {
	Passages      []string // query-relevant passages, in Staan's order
	FullContent   string   // full page as Markdown or text
	Title         string
	PublishedDate string
	Favicon       string
}

func (e *Entry) size() int64 {
	n := len(e.FullContent) + len(e.Title) + len(e.PublishedDate) + len(e.Favicon)
	for _, p := range e.Passages {
		n += len(p) + 16
	}
	return int64(n) + 128 // rough per-entry overhead
}

type item struct {
	key     string
	entry   Entry
	size    int64
	expires time.Time
}

// Cache is a size-limited in-memory cache with a fixed TTL. When the size
// limit is reached, the oldest entries are removed first.
type Cache struct {
	ttl      time.Duration
	maxBytes int64
	now      func() time.Time

	mu    sync.Mutex
	items map[string]*list.Element
	order *list.List // front: oldest
	bytes int64
}

// New creates a cache.
func New(ttl time.Duration, maxBytes int64) *Cache {
	return &Cache{
		ttl:      ttl,
		maxBytes: maxBytes,
		now:      time.Now,
		items:    make(map[string]*list.Element),
		order:    list.New(),
	}
}

// Put stores an entry for the URL, replacing an older one.
func (c *Cache) Put(rawURL string, e Entry) {
	key := Key(rawURL)
	it := &item{key: key, entry: e, size: e.size() + int64(len(key)), expires: c.now().Add(c.ttl)}
	if it.size > c.maxBytes {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.remove(el)
	}
	c.items[key] = c.order.PushBack(it)
	c.bytes += it.size
	c.evict()
}

// Get returns the entry for the URL if present and not expired.
func (c *Cache) Get(rawURL string) (Entry, bool) {
	key := Key(rawURL)
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		return Entry{}, false
	}
	it := el.Value.(*item)
	if !c.now().Before(it.expires) {
		c.remove(el)
		return Entry{}, false
	}
	return it.entry, true
}

// Len returns the number of entries, including expired ones not yet removed.
func (c *Cache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.order.Len()
}

// Bytes returns the approximate size of all entries.
func (c *Cache) Bytes() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bytes
}

// evict removes expired entries from the front and then the oldest entries
// until the size limit is met. All entries share one TTL, so insertion
// order is also expiry order.
func (c *Cache) evict() {
	now := c.now()
	for el := c.order.Front(); el != nil; el = c.order.Front() {
		it := el.Value.(*item)
		if c.bytes <= c.maxBytes && now.Before(it.expires) {
			return
		}
		c.remove(el)
	}
}

func (c *Cache) remove(el *list.Element) {
	it := el.Value.(*item)
	c.order.Remove(el)
	delete(c.items, it.key)
	c.bytes -= it.size
}

// Key normalises a URL: fragment and trailing slashes removed, scheme and
// host lowercased. Unparseable URLs are only stripped of their fragment.
func Key(rawURL string) string {
	s := strings.TrimSpace(rawURL)
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		if i := strings.IndexByte(s, '#'); i >= 0 {
			s = s[:i]
		}
		return strings.TrimRight(s, "/")
	}
	u.Fragment = ""
	u.RawFragment = ""
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath = strings.TrimRight(u.RawPath, "/")
	if u.RawQuery == "" {
		u.ForceQuery = false
	}
	return u.String()
}
