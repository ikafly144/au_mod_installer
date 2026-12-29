package catalog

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
	"path"
	"strings"
	"time"
	"unicode"
)

const (
	defaultVerifyTimeout = 60 * time.Second
	maxVerifyRedirects   = 5
)

var (
	// DefaultAllowedModHosts lists the GitHub hostnames permitted for external Mod downloads.
	DefaultAllowedModHosts = []string{
		"github.com",
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"raw.githubusercontent.com",
		"gist.githubusercontent.com",
	}

	reservedPrefixes = mustParsePrefixes(
		"0.0.0.0/8",          // RFC 1122 "this network"
		"100.64.0.0/10",      // RFC 6598 CGNAT
		"192.0.0.0/24",       // RFC 6890 IETF protocol assignments
		"192.0.2.0/24",       // RFC 5737 TEST-NET-1
		"198.18.0.0/15",      // RFC 2544 benchmarking
		"198.51.100.0/24",    // RFC 5737 TEST-NET-2
		"203.0.113.0/24",     // RFC 5737 TEST-NET-3
		"240.0.0.0/4",        // RFC 1112 reserved
		"255.255.255.255/32", // broadcast
		"100::/64",           // RFC 6666 discard-only
		"2001:db8::/32",      // RFC 3849 documentation
		"2001::/23",          // RFC 2928 IETF protocol assignments
	)

	ErrInvalidURL      = errors.New("invalid external url")
	ErrDisallowedHost  = errors.New("external host is not allowed")
	ErrBlockedAddress  = errors.New("resolved ip address is blocked")
	ErrTooManyRedirect = errors.New("too many redirects")
	ErrFileTooLarge    = errors.New("external file exceeds maximum allowed size")
	ErrSHA256Mismatch  = errors.New("external file sha256 mismatch")
	ErrInvalidSHA256   = errors.New("invalid expected_sha256 format")
	ErrDownloadFailed  = errors.New("failed to download external file")
)

func mustParsePrefixes(raw ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(raw))
	for _, s := range raw {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}

// VerifiedFile holds the verified metadata calculated by the server.
type VerifiedFile struct {
	URL      string
	Filename string
	Size     int64
	SHA256   string
}

// FileVerifier verifies external Mod files and thumbnail URLs.
type FileVerifier interface {
	VerifyExternalFile(ctx context.Context, rawURL, expectedSHA256 string) (*VerifiedFile, error)
	ValidateThumbnailURL(rawURL string) error
}

// ExternalFileVerifier enforces HTTPS, host allowlists, non-private resolved IPs,
// redirect limits, size caps, and streaming SHA-256 verification.
type ExternalFileVerifier struct {
	allowedHosts map[string]string // lowercased hostname -> trusted canonical hostname
	maxBytes     int64
	timeout      time.Duration
	lookupIP     func(ctx context.Context, host string) ([]netip.Addr, error)
	dialContext  func(ctx context.Context, network, addr string) (net.Conn, error)
	httpClient   *http.Client
}

func isValidAllowlistedHost(host string) bool {
	if host == "" || strings.ContainsAny(host, ":/\\@?#") {
		return false
	}
	for _, r := range host {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	if literal, err := netip.ParseAddr(host); err == nil && isBlockedAddr(literal) {
		return false
	}
	return true
}

// NewExternalFileVerifier constructs an ExternalFileVerifier permitting DefaultAllowedModHosts
// plus any additionalHosts.
func NewExternalFileVerifier(additionalHosts []string, maxBytes int64) *ExternalFileVerifier {
	allowed := make(map[string]string, len(DefaultAllowedModHosts)+len(additionalHosts))
	for _, h := range DefaultAllowedModHosts {
		trimmed := strings.ToLower(strings.TrimSpace(h))
		if isValidAllowlistedHost(trimmed) {
			allowed[trimmed] = trimmed
		}
	}
	for _, h := range additionalHosts {
		trimmed := strings.ToLower(strings.TrimSpace(h))
		if isValidAllowlistedHost(trimmed) {
			allowed[trimmed] = trimmed
		}
	}
	if maxBytes <= 0 {
		maxBytes = 256 << 20
	}
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	v := &ExternalFileVerifier{
		allowedHosts: allowed,
		maxBytes:     maxBytes,
		timeout:      defaultVerifyTimeout,
		lookupIP: func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		},
		dialContext: dialer.DialContext,
	}
	v.httpClient = v.buildHTTPClient()
	return v
}

func (v *ExternalFileVerifier) buildHTTPClient() *http.Client {
	tr := &http.Transport{
		Proxy:                 nil, // Never bypass SSRF controls via HTTP(S)_PROXY.
		DialContext:           v.safeDialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   v.timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxVerifyRedirects {
				return ErrTooManyRedirect
			}
			_, err := v.validateAndBuildSafeURL(req.URL)
			return err
		},
	}
}

func isBlockedAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() {
		return true
	}
	for _, p := range reservedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func (v *ExternalFileVerifier) safeDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	if _, ok := v.allowedHosts[strings.ToLower(strings.TrimSpace(host))]; !ok {
		return nil, fmt.Errorf("%w: %s", ErrDisallowedHost, host)
	}

	var ips []netip.Addr
	if literal, err := netip.ParseAddr(host); err == nil {
		ips = []netip.Addr{literal}
	} else {
		ips, err = v.lookupIP(ctx, host)
		if err != nil {
			return nil, fmt.Errorf("%w: resolve %s: %v", ErrDownloadFailed, host, err)
		}
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%w: no addresses for %s", ErrDownloadFailed, host)
	}

	safeIPs := make([]netip.Addr, 0, len(ips))
	for _, ip := range ips {
		if isBlockedAddr(ip) {
			return nil, fmt.Errorf("%w: %s (%s)", ErrBlockedAddress, host, ip.String())
		}
		safeIPs = append(safeIPs, ip.Unmap())
	}

	// Dial the validated IP literal directly so DNS rebinding cannot redirect the connection.
	var lastErr error
	for _, ip := range safeIPs {
		target := net.JoinHostPort(ip.String(), port)
		conn, err := v.dialContext(ctx, network, target)
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func (v *ExternalFileVerifier) validateAndBuildSafeURL(u *url.URL) (string, error) {
	if u == nil || u.Host == "" || u.Opaque != "" {
		return "", ErrInvalidURL
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("%w: only https scheme is allowed", ErrInvalidURL)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidURL)
	}
	port := u.Port()
	if port != "" && port != "443" {
		return "", fmt.Errorf("%w: only port 443 is allowed", ErrInvalidURL)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return "", ErrInvalidURL
	}
	if literal, err := netip.ParseAddr(host); err == nil && isBlockedAddr(literal) {
		return "", fmt.Errorf("%w: %s", ErrBlockedAddress, host)
	}
	// Resolve the hostname from the server-configured allowlist map so only a trusted host string is used.
	allowedHost, ok := v.allowedHosts[host]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrDisallowedHost, host)
	}

	rawPath := strings.TrimPrefix(u.EscapedPath(), "/")
	var cleanSegments []string
	if rawPath != "" {
		for seg := range strings.SplitSeq(rawPath, "/") {
			decoded, err := url.PathUnescape(seg)
			if err != nil {
				return "", fmt.Errorf("%w: invalid path encoding", ErrInvalidURL)
			}
			if seg == "." || seg == ".." || decoded == "." || decoded == ".." ||
				strings.ContainsAny(decoded, `/\@`) {
				return "", fmt.Errorf("%w: invalid path segment", ErrInvalidURL)
			}
			for _, r := range decoded {
				if unicode.IsControl(r) {
					return "", fmt.Errorf("%w: control character in path", ErrInvalidURL)
				}
			}
			cleanSegments = append(cleanSegments, seg)
		}
	}
	cleanPath := "/" + strings.Join(cleanSegments, "/")
	targetURL := "https://" + allowedHost + cleanPath
	if rawQuery := u.Query().Encode(); rawQuery != "" {
		targetURL += "?" + rawQuery
	}
	return targetURL, nil
}

// ValidateThumbnailURL validates that rawURL is an HTTPS URL without credentials or blocked literal IPs.
func (v *ExternalFileVerifier) ValidateThumbnailURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return ErrInvalidURL
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return fmt.Errorf("%w: thumbnail must use https scheme", ErrInvalidURL)
	}
	if u.User != nil {
		return fmt.Errorf("%w: embedded credentials are not allowed", ErrInvalidURL)
	}
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if literal, err := netip.ParseAddr(host); err == nil && isBlockedAddr(literal) {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
	}
	return nil
}

func normalizeExpectedSHA256(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	if len(trimmed) != 64 {
		return "", ErrInvalidSHA256
	}
	if _, err := hex.DecodeString(trimmed); err != nil {
		return "", ErrInvalidSHA256
	}
	return trimmed, nil
}

func sanitizeFilenameCandidate(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 255 || trimmed == "." || trimmed == ".." {
		return ""
	}
	if strings.ContainsAny(trimmed, `/\`) {
		return ""
	}
	for _, r := range trimmed {
		if unicode.IsControl(r) {
			return ""
		}
	}
	return trimmed
}

func isUUIDString(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

func filenameFromContentDisposition(header string) string {
	if header == "" {
		return ""
	}
	_, params, err := mime.ParseMediaType(header)
	if err != nil {
		return ""
	}
	return sanitizeFilenameCandidate(params["filename"])
}

func filenameFromURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	base := path.Base(u.Path)
	if base == "" || base == "/" || base == "." || base == ".." {
		return ""
	}
	return sanitizeFilenameCandidate(base)
}

func resolveVerifiedFilename(contentDisposition string, originalURL, finalURL *url.URL) string {
	if name := filenameFromContentDisposition(contentDisposition); name != "" {
		return name
	}
	finalName := filenameFromURL(finalURL)
	if finalName != "" && !isUUIDString(finalName) {
		return finalName
	}
	if origName := filenameFromURL(originalURL); origName != "" && !isUUIDString(origName) {
		return origName
	}
	if finalName != "" {
		return finalName
	}
	return "downloaded_file"
}

// VerifyExternalFile downloads rawURL with SSRF safeguards, enforces maxBytes,
// calculates the SHA-256 digest while streaming, and verifies expectedSHA256 when provided.
func (v *ExternalFileVerifier) VerifyExternalFile(ctx context.Context, rawURL, expectedSHA256 string) (*VerifiedFile, error) {
	normExpected, err := normalizeExpectedSHA256(expectedSHA256)
	if err != nil {
		return nil, err
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	targetURL, err := v.validateAndBuildSafeURL(u)
	if err != nil {
		return nil, err
	}

	reqCtx, cancel := context.WithTimeout(ctx, v.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidURL, err)
	}
	req.Header.Set("User-Agent", "au-mod-installer-verifier/2.0")

	resp, err := v.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, ErrDisallowedHost) ||
			errors.Is(err, ErrBlockedAddress) ||
			errors.Is(err, ErrTooManyRedirect) ||
			errors.Is(err, ErrInvalidURL) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrDownloadFailed, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: unexpected status %d", ErrDownloadFailed, resp.StatusCode)
	}
	if resp.ContentLength > v.maxBytes {
		return nil, fmt.Errorf("%w: content-length %d exceeds %d", ErrFileTooLarge, resp.ContentLength, v.maxBytes)
	}

	hasher := sha256.New()
	n, err := io.Copy(hasher, io.LimitReader(resp.Body, v.maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: read body: %w", ErrDownloadFailed, err)
	}
	if n > v.maxBytes {
		return nil, fmt.Errorf("%w: exceeded %d bytes", ErrFileTooLarge, v.maxBytes)
	}

	actualSHA256 := hex.EncodeToString(hasher.Sum(nil))
	if normExpected != "" && actualSHA256 != normExpected {
		return nil, fmt.Errorf("%w: expected %s got %s", ErrSHA256Mismatch, normExpected, actualSHA256)
	}

	return &VerifiedFile{
		URL:      targetURL,
		Filename: resolveVerifiedFilename(resp.Header.Get("Content-Disposition"), u, resp.Request.URL),
		Size:     n,
		SHA256:   actualSHA256,
	}, nil
}
