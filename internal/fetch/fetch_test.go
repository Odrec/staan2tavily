package fetch

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func defaultBlocked() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16",
		"100.64.0.0/10", "169.254.0.0/16", "224.0.0.0/4", "255.255.255.255/32",
		"::/128", "::1/128", "fc00::/7", "fe80::/10", "ff00::/8",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

func portOf(t *testing.T, srv *httptest.Server) int {
	t.Helper()
	u, _ := url.Parse(srv.URL)
	p, _ := strconv.Atoi(u.Port())
	return p
}

// newFetcher allows the test server's port and blocks the given ranges.
func newFetcher(t *testing.T, srv *httptest.Server, blocked []netip.Prefix) *Fetcher {
	ports := []int{80, 443}
	if srv != nil {
		ports = append(ports, portOf(t, srv))
	}
	return New(Options{
		Timeout:      2 * time.Second,
		MaxBytes:     1000,
		AllowedPorts: ports,
		BlockedCIDRs: blocked,
		UserAgent:    "test-agent",
	})
}

func expectReason(t *testing.T, err error, want string) {
	t.Helper()
	if got := Reason(err); got != want {
		t.Errorf("reason = %q (%v), want %q", got, err, want)
	}
}

func TestIPBlocked(t *testing.T) {
	f := New(Options{BlockedCIDRs: defaultBlocked()})
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.20.0.1", "192.168.1.1", "169.254.169.254", "100.64.0.1",
		"0.0.0.0", "224.0.0.1", "255.255.255.255", "::1", "::", "fd00::1", "fe80::1", "ff02::1",
		"::ffff:10.0.0.1", "::ffff:127.0.0.1", "64:ff9b::a00:1", "fe80::1%eth0",
	}
	for _, s := range blocked {
		if !f.IPBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s not blocked", s)
		}
	}
	for _, s := range []string{"131.173.0.1", "8.8.8.8", "2001:db8::1", "::ffff:8.8.8.8", "64:ff9b::808:808"} {
		if f.IPBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s blocked", s)
		}
	}
}

func TestBlocksInternalIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached internal server")
	}))
	defer srv.Close()
	_, err := newFetcher(t, srv, defaultBlocked()).Fetch(context.Background(), srv.URL)
	expectReason(t, err, ReasonBlocked)
}

func TestBlocksNameResolvingToInternalIP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached internal server")
	}))
	defer srv.Close()
	u := "http://localhost:" + strconv.Itoa(portOf(t, srv)) + "/"
	_, err := newFetcher(t, srv, defaultBlocked()).Fetch(context.Background(), u)
	expectReason(t, err, ReasonBlocked)
}

func TestBlocksRedirectToInternalIP(t *testing.T) {
	// The target listens on 127.0.0.2, which is blocked; the first server on
	// 127.0.0.1 is allowed and redirects there.
	ln, err := net.Listen("tcp", "127.0.0.2:0")
	if err != nil {
		t.Skip("cannot listen on 127.0.0.2:", err)
	}
	target := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("redirect reached internal server")
	}))
	target.Listener.Close()
	target.Listener = ln
	target.Start()
	defer target.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/secret", http.StatusFound)
	}))
	defer srv.Close()

	f := New(Options{
		Timeout:      2 * time.Second,
		MaxBytes:     1000,
		AllowedPorts: []int{portOf(t, srv), portOf(t, target)},
		BlockedCIDRs: []netip.Prefix{netip.MustParsePrefix("127.0.0.2/32")},
	})
	_, err = f.Fetch(context.Background(), srv.URL)
	expectReason(t, err, ReasonBlocked)
}

func TestBlocksPortAndScheme(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("request reached server on a blocked port")
	}))
	defer srv.Close()
	f := newFetcher(t, nil, nil) // only 80 and 443 allowed
	_, err := f.Fetch(context.Background(), srv.URL)
	expectReason(t, err, ReasonBlocked)
	_, err = f.Fetch(context.Background(), "ftp://example.com/file")
	expectReason(t, err, ReasonUnsupported)
	_, err = f.Fetch(context.Background(), "file:///etc/passwd")
	expectReason(t, err, ReasonUnsupported)
}

func TestTooManyRedirects(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		http.Redirect(w, r, srv.URL+"/?n="+strconv.Itoa(n+1), http.StatusFound)
	}))
	defer srv.Close()
	_, err := newFetcher(t, srv, nil).Fetch(context.Background(), srv.URL)
	if err == nil || !strings.Contains(err.Error(), "redirects") {
		t.Errorf("expected redirect error, got %v", err)
	}
}

func serve(ct, body string, status int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

func TestHTMLToMarkdown(t *testing.T) {
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Test page</title></head><body>
			<nav>Menu</nav><article><h1>Heading</h1>
			<p>This is the <strong>main</strong> text of the article, long enough to count as content.</p>
			<p><a href="/rel">relative link</a></p></article></body></html>`))
	}))
	defer srv.Close()
	f := newFetcher(t, srv, nil)
	f.opts.MaxBytes = 100000
	page, err := f.Fetch(context.Background(), srv.URL+"/page#frag")
	if err != nil {
		t.Fatal(err)
	}
	if ua != "test-agent" {
		t.Errorf("user agent %q", ua)
	}
	if !strings.Contains(page.Content, "**main**") || !strings.Contains(page.Content, srv.URL+"/rel") {
		t.Errorf("unexpected markdown: %q", page.Content)
	}
	if page.Title != "Test page" {
		t.Errorf("title %q", page.Title)
	}
}

func TestCharset(t *testing.T) {
	// "Grüße" in ISO-8859-1
	srv := serve("text/plain; charset=iso-8859-1", "Gr\xfc\xdfe", 200)
	defer srv.Close()
	page, err := newFetcher(t, srv, nil).Fetch(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if page.Content != "Grüße" {
		t.Errorf("content %q", page.Content)
	}
}

func TestFailures(t *testing.T) {
	tests := []struct {
		name, ct, body string
		status         int
		want           string
	}{
		{"pdf", "application/pdf", "%PDF-1.4", 200, ReasonUnsupported},
		{"too large", "text/plain", strings.Repeat("x", 1001), 200, ReasonTooLarge},
		{"not found", "text/html", "nope", 404, ReasonNotFound},
		{"gone", "text/html", "nope", 410, ReasonNotFound},
		{"server error", "text/html", "oops", 500, ReasonError},
		{"binary without type", "", "\x00\x01\x02\x03binary", 200, ReasonUnsupported},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := serve(tc.ct, tc.body, tc.status)
			defer srv.Close()
			_, err := newFetcher(t, srv, nil).Fetch(context.Background(), srv.URL)
			expectReason(t, err, tc.want)
		})
	}
}

func TestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}))
	defer srv.Close()
	f := newFetcher(t, srv, nil)
	f.opts.Timeout = 200 * time.Millisecond
	_, err := f.Fetch(context.Background(), srv.URL)
	expectReason(t, err, ReasonTimeout)
}
