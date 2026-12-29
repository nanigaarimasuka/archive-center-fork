package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/risulongmemory/archive-center-go/internal/store"
	"golang.org/x/net/html"
)

// How long one source may take. A server that never answers must not hold the
// whole job.
var sourceDiscoveryFetchTimeout = time.Minute

// The network, which tests replace.
var (
	discoveryLookup = net.DefaultResolver.LookupIPAddr
	discoveryDialer = &net.Dialer{Timeout: 15 * time.Second}
	discoveryDial   = discoveryDialer.DialContext
)

// discoveryRefusal is a source that is not taken, with the reason as a code.
type discoveryRefusal struct{ code, text string }

func (r discoveryRefusal) Error() string { return r.text }

const (
	discoveryBlocked   = "blocked_by_access_policy"
	discoveryWrongType = "unsupported_content_type"
	discoveryTooLarge  = "response_too_large"
)

func discoveryFetchErrorCode(err error) string {
	if refusal, ok := errors.AsType[discoveryRefusal](err); ok {
		return refusal.code
	}
	return "fetch_failed"
}

// Networks that are not for the public, beyond those net.IP knows.
var discoveryForbiddenNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("64:ff9b::/96"),
}

func validateDiscoveryURL(ctx context.Context, raw string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return nil, errors.New("only absolute HTTP(S) source URLs are allowed")
	}
	if parsed.User != nil {
		return nil, discoveryRefusal{discoveryBlocked, "source URL credentials are forbidden"}
	}
	port := parsed.Port()
	if port != "" && !((parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443")) {
		return nil, discoveryRefusal{discoveryBlocked, "source URL uses a disallowed port"}
	}
	for key := range parsed.Query() {
		normalized := strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(key))
		if strings.Contains(normalized, "token") || strings.Contains(normalized, "apikey") || strings.Contains(normalized, "password") || strings.Contains(normalized, "secret") {
			return nil, discoveryRefusal{discoveryBlocked, "source URL contains a secret-like query parameter"}
		}
	}
	if _, err := discoveryAddresses(ctx, parsed.Hostname()); err != nil {
		return nil, err
	}
	parsed.Fragment = ""
	return parsed, nil
}

// discoveryAddresses are the addresses of a host, all of them public.
func discoveryAddresses(ctx context.Context, host string) ([]net.IPAddr, error) {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil, discoveryRefusal{discoveryBlocked, "private or local source host is forbidden"}
	}
	addresses, err := discoveryLookup(ctx, host)
	if err != nil || len(addresses) == 0 {
		return nil, errors.New("source host could not be resolved")
	}
	for _, address := range addresses {
		if !discoveryPublicAddress(address.IP) {
			return nil, discoveryRefusal{discoveryBlocked, "source host resolves to a forbidden network"}
		}
	}
	return addresses, nil
}

func discoveryPublicAddress(ip net.IP) bool {
	address, ok := netip.AddrFromSlice(ip)
	address = address.Unmap()
	if !ok || !address.IsGlobalUnicast() || address.IsPrivate() {
		return false
	}
	for _, network := range discoveryForbiddenNetworks {
		if network.Contains(address) {
			return false
		}
	}
	return true
}

// discoveryDialContext connects to an address that was checked. The name is not
// looked up again: the second answer could be a private address.
func discoveryDialContext(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := discoveryAddresses(ctx, host)
	if err != nil {
		return nil, err
	}
	var refused []error
	for _, one := range addresses {
		connection, err := discoveryDial(ctx, network, net.JoinHostPort(one.IP.String(), port))
		if err == nil {
			return connection, nil
		}
		refused = append(refused, err)
	}
	return nil, errors.Join(refused...)
}

// discoveryDownload is a public document or image.
type discoveryDownload struct {
	requested, final *url.URL
	status           int
	header           http.Header
	mediaType        string
	body             []byte
}

// downloadDiscovery gets a public URL. allowed says for a media type why it is
// refused, or nothing.
func downloadDiscovery(ctx context.Context, rawURL, accept string, http2 bool, allowed func(mediaType string, err error) error) (discoveryDownload, error) {
	parsed, err := validateDiscoveryURL(ctx, rawURL)
	if err != nil {
		return discoveryDownload{}, err
	}
	transport := &http.Transport{DialContext: discoveryDialContext, ForceAttemptHTTP2: http2, DisableKeepAlives: true}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: sourceDiscoveryFetchTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("redirect limit exceeded")
		}
		_, err := validateDiscoveryURL(req.Context(), req.URL.String())
		return err
	}}
	req := (&http.Request{Method: http.MethodGet, URL: parsed, Header: http.Header{"User-Agent": {SourceDiscoveryUserAgent}, "Accept": {accept}}}).WithContext(ctx)
	resp, err := client.Do(req)
	if err != nil {
		return discoveryDownload{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return discoveryDownload{}, fmt.Errorf("source returned HTTP %d", resp.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err := allowed(mediaType, err); err != nil {
		return discoveryDownload{}, err
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, sourceDiscoveryMaxBytes+1))
	if err != nil {
		return discoveryDownload{}, err
	}
	if len(body) > sourceDiscoveryMaxBytes {
		return discoveryDownload{}, discoveryRefusal{discoveryTooLarge, "source response exceeds size limit"}
	}
	return discoveryDownload{requested: parsed, final: resp.Request.URL, status: resp.StatusCode, header: resp.Header, mediaType: mediaType, body: body}, nil
}

func discoveryDocumentType(mediaType string, err error) error {
	if err != nil {
		return discoveryRefusal{discoveryWrongType, "source content type is missing or invalid"}
	}
	switch mediaType {
	case "text/html", "text/plain", "application/json", "application/ld+json":
		return nil
	}
	return discoveryRefusal{discoveryWrongType, fmt.Sprintf("source MIME %q is not allowed", mediaType)}
}

func discoveryImageType(mediaType string, err error) error {
	if err != nil || !strings.HasPrefix(mediaType, "image/") {
		return discoveryRefusal{discoveryWrongType, "source MIME is not an image"}
	}
	return nil
}

func fetchDiscoverySource(ctx context.Context, source store.SourceDiscoverySource) (map[string]any, []map[string]any, error) {
	got, err := downloadDiscovery(ctx, source.URL, "text/html, application/json, text/plain;q=0.8", false, discoveryDocumentType)
	if err != nil {
		return nil, nil, err
	}
	if discoveryRobotsDenied(got.header, got.body, got.mediaType) {
		return nil, nil, discoveryRefusal{discoveryBlocked, "source access policy forbids automated analysis"}
	}
	sum := sha256.Sum256(got.body)
	text, err := discoveryUTF8(got.body, got.header.Get("Content-Type"))
	if err != nil {
		return nil, nil, err
	}
	var page *html.Node
	var sections []map[string]any
	if got.mediaType == "text/html" {
		if page, err = parseDiscoveryHTML(text); err == nil {
			sections = discoveryPageSections(page)
		}
	} else {
		sections, err = discoverySections(text, got.mediaType)
	}
	if err != nil {
		return nil, nil, err
	}
	observation := map[string]any{
		"requested_url": got.requested.String(), "final_url": got.final.String(),
		"source_type": source.SourceType, "access_class": source.AccessClass,
		"policy_basis": "user_confirmed_public_source", "http_status": got.status,
		"media_type": got.mediaType, "byte_length": len(got.body),
		"document_sha256": hex.EncodeToString(sum[:]), "retrieved_at": time.Now().UTC(),
		"raw_retention": "local_reference_document", "section_count": len(sections),
		"source_profile": sourceDiscoveryProfileForURL(got.final.String()),
		"_raw_body":      string(text),
	}
	if title := discoveryDocumentTitleFromSections(sections); title != "" {
		observation["document_title"] = title
	}
	if page != nil {
		observation["internal_source_links"] = discoveryHTMLInternalLinks(got.final, page)
		visuals := []map[string]any{}
		visualExceptions := []map[string]any{}
		for _, asset := range discoveryHTMLImageAssets(got.final, page) {
			visual, err := fetchDiscoveryImageObservation(ctx, stringFromMap(asset, "url"), stringFromMap(asset, "alt"))
			if err != nil {
				visualExceptions = append(visualExceptions, map[string]any{"url": asset["url"], "code": discoveryFetchErrorCode(err), "message": err.Error()})
				continue
			}
			visuals = append(visuals, visual)
		}
		observation["visual_observations"] = visuals
		observation["visual_exceptions"] = visualExceptions
	}
	return observation, sections, nil
}

func fetchDiscoveryImageObservation(ctx context.Context, rawURL, alt string) (map[string]any, error) {
	got, err := downloadDiscovery(ctx, rawURL, "image/*", true, discoveryImageType)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(got.body)
	return map[string]any{"source_url": rawURL, "final_url": got.final.String(), "media_type": got.mediaType, "byte_length": len(got.body), "image_sha256": hex.EncodeToString(sum[:]), "alt_text": alt, "region_locator": map[string]any{"type": "whole_image"}, "raw_retention": "none", "redistribution": "not_included", "review_state": "pending", "admission_eligible": false}, nil
}
