package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

// fakeInternet makes hosts lead to handler. The names of hosts tell their
// addresses; others are unknown. It returns the addresses that were dialed.
func fakeInternet(t *testing.T, hosts map[string][]string, handler http.HandlerFunc) *[]string {
	t.Helper()
	server := httptest.NewServer(handler)
	oldLookup, oldDial := discoveryLookup, discoveryDial
	t.Cleanup(func() { discoveryLookup, discoveryDial = oldLookup, oldDial; server.Close() })
	dialed := &[]string{}
	discoveryLookup = func(_ context.Context, host string) ([]net.IPAddr, error) {
		found := []net.IPAddr{}
		if ip := net.ParseIP(host); ip != nil {
			return append(found, net.IPAddr{IP: ip}), nil
		}
		for _, text := range hosts[host] {
			found = append(found, net.IPAddr{IP: net.ParseIP(text)})
		}
		if hosts[host] == nil {
			return nil, errors.New("no such host")
		}
		return found, nil
	}
	discoveryDial = func(ctx context.Context, network, address string) (net.Conn, error) {
		*dialed = append(*dialed, address)
		if strings.HasPrefix(address, "9.9.9.9:") {
			return nil, errors.New("9.9.9.9 is down")
		}
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}
	return dialed
}

func TestDiscoveryAddressRules(t *testing.T) {
	fakeInternet(t, map[string][]string{"wiki.example": {"1.1.1.1"}, "mixed.example": {"1.1.1.1", "10.0.0.1"}, "empty.example": {}}, nil)
	for raw, want := range map[string]string{
		"https://wiki.example/a#part": "", "http://wiki.example:80/": "", "https://WIKI.example.:443/x": "", "https://[2606:4700:4700::1111]/": "",
		"": "only absolute", "/a": "only absolute", "ftp://wiki.example/": "only absolute", "https:///a": "only absolute", "http://%zz/": "only absolute",
		"https://me@wiki.example/": "credentials", "http://wiki.example:443/": "disallowed port", "https://wiki.example:80/": "disallowed port", "https://wiki.example:8443/": "disallowed port",
		"https://wiki.example/?access_token=1": "secret-like", "https://wiki.example/?API-Key=1": "secret-like", "https://wiki.example/?api_key=1": "secret-like",
		"https://wiki.example/?user_password=1": "secret-like", "https://wiki.example/?x-secret=1": "secret-like",
		"http://localhost/": "private or local", "http://a.localhost/": "private or local", "http://nas.local/": "private or local", "http://metadata.google.internal./": "private or local",
		"https://unknown.example/": "could not be resolved", "https://empty.example/": "could not be resolved", "https://mixed.example/": "forbidden network",
		"http://127.0.0.1/": "forbidden network", "http://169.254.169.254/": "forbidden network", "http://192.168.0.1/": "forbidden network", "http://100.64.0.1/": "forbidden network",
		"http://0.0.0.0/": "forbidden network", "http://0.1.2.3/": "forbidden network", "http://192.0.0.192/": "forbidden network", "http://224.0.0.1/": "forbidden network", "http://255.255.255.255/": "forbidden network",
		"http://[::1]/": "forbidden network", "http://[::]/": "forbidden network", "http://[fe80::1]/": "forbidden network", "http://[fd00::1]/": "forbidden network", "http://[ff02::1]/": "forbidden network",
		"http://[::ffff:127.0.0.1]/": "forbidden network", "http://[64:ff9b::7f00:1]/": "forbidden network",
	} {
		got, err := validateDiscoveryURL(context.Background(), raw)
		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", raw, err, want)
		}
		if err == nil && got.Fragment != "" {
			t.Errorf("%q keeps %q", raw, got.Fragment)
		}
	}
	if discoveryPublicAddress(nil) || discoveryPublicAddress(net.IP{1, 2}) {
		t.Error("no address is public")
	}
}

func TestDiscoveryDialsOnlyWhatWasChecked(t *testing.T) {
	if discoveryDialer.Timeout != 15*time.Second {
		t.Errorf("an address may take %v", discoveryDialer.Timeout)
	}
	dialed := fakeInternet(t, map[string][]string{"two.example": {"9.9.9.9", "1.1.1.1"}, "down.example": {"9.9.9.9"}}, func(http.ResponseWriter, *http.Request) {})
	connection, err := discoveryDialContext(context.Background(), "tcp", "two.example:80")
	if err != nil {
		t.Fatal(err)
	}
	connection.Close()
	if want := []string{"9.9.9.9:80", "1.1.1.1:80"}; !reflect.DeepEqual(*dialed, want) {
		t.Errorf("dialed %v", *dialed)
	}
	for address, want := range map[string]string{"down.example:80": "9.9.9.9 is down", "two.example": "missing port", "10.0.0.1:80": "forbidden network"} {
		if _, err := discoveryDialContext(context.Background(), "tcp", address); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", address, err)
		}
	}
	// The name leads to a private address the second time.
	public, lookups := discoveryLookup, 0
	discoveryLookup = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		if lookups++; lookups > 1 {
			return []net.IPAddr{{IP: net.IPv4(127, 0, 0, 1)}}, nil
		}
		return public(ctx, host)
	}
	*dialed = nil
	if _, _, err := fetchDiscoverySource(context.Background(), store.SourceDiscoverySource{URL: "http://two.example/"}); err == nil || len(*dialed) != 0 || discoveryFetchErrorCode(err) != "blocked_by_access_policy" {
		t.Errorf("dialed %v: %v", *dialed, err)
	}
}

func TestDiscoveryFetch(t *testing.T) {
	page := `<html><head><title>Mina of the Wiki</title></head><body><h1>Mina</h1><p>Mina reads old books.</p><a href="/wiki/other">Other</a>
		<img src="/good.png" alt="Mina herself"><img src="/bad.png" alt="no image"></body></html>`
	fakeInternet(t, map[string][]string{"wiki.example": {"1.1.1.1"}, "secret.example": {"9.9.9.9"}}, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("User-Agent") != SourceDiscoveryUserAgent || r.Method != "GET" {
			t.Errorf("asked as %q %s", r.Header.Get("User-Agent"), r.Method)
		}
		answer := func(mediaType, body string) {
			w.Header()["Content-Type"] = []string{mediaType}
			fmt.Fprint(w, body)
		}
		switch path := r.URL.Path; path {
		case "/page":
			if !strings.HasPrefix(r.Header.Get("Accept"), "text/html") {
				t.Errorf("accepts %q", r.Header.Get("Accept"))
			}
			answer("text/html; charset=utf-8", page)
		case "/moved":
			http.Redirect(w, r, "/page", http.StatusFound)
		case "/round":
			http.Redirect(w, r, "/round", http.StatusFound)
		case "/inside":
			http.Redirect(w, r, "http://127.0.0.1/admin", http.StatusFound)
		case "/good.png":
			answer("image/png", "PNG")
		case "/bad.png", "/broken-type":
			answer(";", "x")
		case "/json":
			answer("application/json", `{"b":1, "a":"text"}`)
		case "/pdf":
			answer("application/pdf", "%PDF")
		case "/noai":
			w.Header().Set("X-Robots-Tag", "NoAI")
			answer("text/plain", "x")
		case "/limit":
			answer("text/plain", strings.Repeat("x", sourceDiscoveryMaxBytes))
		case "/large":
			answer("text/plain", strings.Repeat("x", sourceDiscoveryMaxBytes+1))
		case "/cut":
			w.Header().Set("Content-Length", "100")
			answer("text/plain", "half")
		case "/hangs":
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	fetch := func(url string) (map[string]any, []map[string]any, error) {
		return fetchDiscoverySource(context.Background(), store.SourceDiscoverySource{URL: url, SourceType: "community_wiki", AccessClass: "public"})
	}
	got, sections, err := fetch("http://wiki.example/moved#top")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(page))
	for key, want := range map[string]any{
		"requested_url": "http://wiki.example/moved", "final_url": "http://wiki.example/page", "source_type": "community_wiki", "access_class": "public",
		"http_status": 200, "media_type": "text/html", "byte_length": len(page), "document_sha256": hex.EncodeToString(sum[:]), "section_count": len(sections), "_raw_body": page,
		"document_title": "Mina of the Wiki", "internal_source_links": []string{"http://wiki.example/wiki/other"},
	} {
		if !reflect.DeepEqual(got[key], want) {
			t.Errorf("%s: %v, want %v", key, got[key], want)
		}
	}
	image := sha256.Sum256([]byte("PNG"))
	visuals, refused := got["visual_observations"].([]map[string]any), got["visual_exceptions"].([]map[string]any)
	if len(visuals) != 1 || visuals[0]["image_sha256"] != hex.EncodeToString(image[:]) || visuals[0]["alt_text"] != "Mina herself" || visuals[0]["raw_retention"] != "none" || visuals[0]["byte_length"] != 3 {
		t.Errorf("images %v", visuals)
	}
	if want := []map[string]any{{"url": "http://wiki.example/bad.png", "code": "unsupported_content_type", "message": "source MIME is not an image"}}; !reflect.DeepEqual(refused, want) {
		t.Errorf("refused %v", refused)
	}
	if got, sections, err := fetch("http://wiki.example/json"); err != nil || len(sections) != 1 || sections[0]["excerpt"] != `{"a":"text","b":1}` || got["visual_observations"] != nil || got["document_title"] != nil {
		t.Errorf("JSON: %v %v %v", got, sections, err)
	}
	if got, _, err := fetch("http://wiki.example/limit"); err != nil || got["byte_length"] != sourceDiscoveryMaxBytes {
		t.Errorf("the largest document: %v", err)
	}
	sourceDiscoveryFetchTimeout = 200 * time.Millisecond
	defer func() { sourceDiscoveryFetchTimeout = time.Minute }()
	for path, want := range map[string]string{
		"wiki.example/none": "fetch_failed source returned HTTP 404", "wiki.example/round": "redirect limit exceeded", "wiki.example/inside": "blocked_by_access_policy",
		"wiki.example/broken-type": "unsupported_content_type source content type is missing", "wiki.example/pdf": `unsupported_content_type source MIME "application/pdf"`,
		"wiki.example/noai": "blocked_by_access_policy source access policy", "wiki.example/large": "response_too_large", "wiki.example/cut": "fetch_failed unexpected EOF",
		"wiki.example/hangs": "fetch_failed", "secret.example/": "fetch_failed", "10.0.0.1/": "blocked_by_access_policy",
	} {
		got, sections, err := fetch("http://" + path)
		if err == nil || got != nil || sections != nil || !strings.Contains(discoveryFetchErrorCode(err)+" "+err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
	if _, err := fetchDiscoveryImageObservation(context.Background(), "http://10.0.0.1/", ""); err == nil {
		t.Error("a private image was fetched")
	}
}

func TestDiscoveryPageDetails(t *testing.T) {
	base, _ := url.Parse("https://wiki.example/a/")
	if got := discoveryHTMLImageAssets(base, pageOf(t, `<img alt="none"><img src="data:image/png;base64,x"><img src="http://%zz/"><img src="b.png" alt=" B ">`)); len(got) != 1 || got[0]["url"] != "https://wiki.example/a/b.png" {
		t.Errorf("images %v", got)
	}
	robots := `<meta name="robots" content="noindex">`
	for body, want := range map[string]bool{robots: true, strings.ToUpper(robots): true, "<p>noindex</p>": false, strings.Repeat(" ", 32768) + robots: false, `<meta name='robots' content="all">`: false} {
		if got := discoveryRobotsDenied(http.Header{}, []byte(body), "text/html"); got != want {
			t.Errorf("%.40q: %v", body, got)
		}
	}
	if discoveryRobotsDenied(http.Header{}, []byte(robots), "text/plain") {
		t.Error("plain text has no robots line")
	}
}

func TestDiscoveryFollowsFourRedirects(t *testing.T) {
	fakeInternet(t, map[string][]string{"wiki.example": {"1.1.1.1"}}, func(w http.ResponseWriter, r *http.Request) {
		left := len(r.URL.Path) - 1
		switch {
		case r.URL.Path == "/choice":
			w.WriteHeader(300)
		case left > 0:
			http.Redirect(w, r, r.URL.Path[:left], http.StatusFound)
		}
	})
	anything := func(string, error) error { return nil }
	for path, want := range map[string]string{"/xxxx": "", "/xxxxx": "redirect limit exceeded", "/choice": "source returned HTTP 300"} {
		_, err := downloadDiscovery(context.Background(), "http://wiki.example"+path, "*/*", false, anything)
		if (err == nil) != (want == "") || !strings.Contains(errorString(err), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
}

func TestDiscoveryImageType(t *testing.T) {
	for header, ok := range map[string]bool{"image/png": true, "image/svg+xml; charset=utf-8": true, "text/html": false, "": false, "image/png; broken": false} {
		kind, _, err := mime.ParseMediaType(header)
		if err := discoveryImageType(kind, err); (err == nil) != ok {
			t.Errorf("%q: %v", header, err)
		}
	}
}
