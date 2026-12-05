// Package fetch downloads web pages for /extract on a cache miss and turns
// them into Markdown. It refuses to connect to internal addresses.
package fetch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"syscall"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"
	"golang.org/x/net/html/charset"
)

// Failure reasons, as reported in failed_results.
const (
	ReasonTimeout     = "timeout"
	ReasonBlocked     = "blocked"
	ReasonNotFound    = "not_found"
	ReasonUnsupported = "unsupported"
	ReasonTooLarge    = "too_large"
	ReasonError       = "error"
)

// MaxRedirects is the number of redirects followed.
const MaxRedirects = 5

// Errors returned by Fetch, possibly wrapped. Reason maps them to failure reasons.
var (
	ErrBlocked     = errors.New("destination not allowed")
	ErrUnsupported = errors.New("unsupported")
	ErrTooLarge    = errors.New("response too large")
	ErrNotFound    = errors.New("not found")
)

// nat64 is the well-known NAT64 prefix; addresses in it embed an IPv4 address.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// Options configures a Fetcher.
type Options struct {
	Timeout      time.Duration
	MaxBytes     int64
	AllowedPorts []int
	BlockedCIDRs []netip.Prefix
	UserAgent    string
}

// Page is a fetched and converted page.
type Page struct {
	URL     string // final URL after redirects
	Title   string
	Content string // Markdown for HTML, the text itself for text/plain
}

// Fetcher downloads pages.
type Fetcher struct {
	opts   Options
	client *http.Client
}

// New creates a Fetcher.
func New(opts Options) *Fetcher {
	f := &Fetcher{opts: opts}
	dialer := &net.Dialer{
		Timeout:   opts.Timeout,
		KeepAlive: 30 * time.Second,
		Control:   f.control,
	}
	transport := &http.Transport{
		Proxy:                 nil, // a proxy would hide the real destination from the address check
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   opts.Timeout,
		ResponseHeaderTimeout: opts.Timeout,
	}
	f.client = &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > MaxRedirects {
				return fmt.Errorf("more than %d redirects", MaxRedirects)
			}
			return f.checkURL(req.URL)
		},
	}
	return f
}

// control runs after DNS resolution, right before each connection, also for
// redirects. Checking here catches names that resolve to internal addresses
// and DNS rebinding.
func (f *Fetcher) control(network, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrBlocked, err)
	}
	if !f.portAllowed(int(ap.Port())) {
		return fmt.Errorf("%w: port %d", ErrBlocked, ap.Port())
	}
	if f.IPBlocked(ap.Addr()) {
		return fmt.Errorf("%w: address %s", ErrBlocked, ap.Addr())
	}
	return nil
}

// IPBlocked reports whether the address is in one of the blocked ranges.
// IPv4-mapped and NAT64 addresses are checked as the IPv4 address they carry.
func (f *Fetcher) IPBlocked(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	candidates := []netip.Addr{ip}
	if ip.Is6() && nat64.Contains(ip) {
		b := ip.As16()
		candidates = append(candidates, netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}))
	}
	for _, c := range candidates {
		if !c.IsValid() {
			return true
		}
		for _, p := range f.opts.BlockedCIDRs {
			if p.Contains(c) {
				return true
			}
		}
	}
	return false
}

func (f *Fetcher) portAllowed(port int) bool {
	return slices.Contains(f.opts.AllowedPorts, port)
}

// checkURL rejects schemes and ports early so the error is clear. The
// address check itself happens at connection time.
func (f *Fetcher) checkURL(u *url.URL) error {
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return fmt.Errorf("%w: scheme %q", ErrUnsupported, u.Scheme)
	}
	if u.Hostname() == "" {
		return fmt.Errorf("%w: no host", ErrUnsupported)
	}
	port := u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
	}
	var p int
	if _, err := fmt.Sscanf(port, "%d", &p); err != nil || !f.portAllowed(p) {
		return fmt.Errorf("%w: port %s", ErrBlocked, port)
	}
	return nil
}

// Fetch downloads a page and converts it. Errors can be turned into a
// failure reason with Reason.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (*Page, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	u.Fragment, u.RawFragment = "", ""
	if err := f.checkURL(u); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(ctx, f.opts.Timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	req.Header.Set("User-Agent", f.opts.UserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.1")

	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return nil, fmt.Errorf("%w: HTTP %d", ErrNotFound, resp.StatusCode)
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > f.opts.MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooLarge, resp.ContentLength)
	}

	ct := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(ct)
	switch mediaType {
	case "text/html", "application/xhtml+xml", "text/plain", "":
	default:
		return nil, fmt.Errorf("%w: content type %s", ErrUnsupported, mediaType)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, f.opts.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > f.opts.MaxBytes {
		return nil, fmt.Errorf("%w: more than %d bytes", ErrTooLarge, f.opts.MaxBytes)
	}
	if mediaType == "" {
		ct = http.DetectContentType(body)
		mediaType, _, _ = mime.ParseMediaType(ct)
		if mediaType != "text/html" && mediaType != "text/plain" {
			return nil, fmt.Errorf("%w: content type %s", ErrUnsupported, mediaType)
		}
	}

	r, err := charset.NewReader(bytes.NewReader(body), ct)
	if err != nil {
		return nil, fmt.Errorf("%w: charset: %v", ErrUnsupported, err)
	}
	text, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}

	page := &Page{URL: resp.Request.URL.String()}
	if mediaType == "text/plain" {
		page.Content = strings.TrimSpace(string(text))
	} else {
		page.Title, page.Content = htmlToMarkdown(text, resp.Request.URL)
	}
	if page.Content == "" {
		return nil, fmt.Errorf("%w: no content", ErrUnsupported)
	}
	return page, nil
}

// htmlToMarkdown extracts the main content and converts it to Markdown.
// If readability finds nothing, the whole page is converted.
func htmlToMarkdown(doc []byte, pageURL *url.URL) (title, markdown string) {
	article, err := readability.FromReader(bytes.NewReader(doc), pageURL)
	if err == nil && article.Node != nil {
		title = article.Title()
		var buf bytes.Buffer
		if article.RenderHTML(&buf) == nil {
			if md, err := htmltomarkdown.ConvertString(buf.String()); err == nil {
				markdown = strings.TrimSpace(md)
			}
		}
	}
	if markdown == "" {
		if md, err := htmltomarkdown.ConvertString(string(doc)); err == nil {
			markdown = strings.TrimSpace(md)
		}
	}
	return title, markdown
}

// Reason maps a Fetch error to a failure reason.
func Reason(err error) string {
	var netErr net.Error
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrBlocked):
		return ReasonBlocked
	case errors.Is(err, ErrUnsupported):
		return ReasonUnsupported
	case errors.Is(err, ErrTooLarge):
		return ReasonTooLarge
	case errors.Is(err, ErrNotFound):
		return ReasonNotFound
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled),
		errors.As(err, &netErr) && netErr.Timeout():
		return ReasonTimeout
	default:
		return ReasonError
	}
}
