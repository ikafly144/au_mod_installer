package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestVerifier(t *testing.T, srv *httptest.Server, allowedHosts []string, maxBytes int64) *ExternalFileVerifier {
	t.Helper()
	v := NewExternalFileVerifier(allowedHosts, maxBytes)
	srvURL, err := url.Parse(srv.URL)
	require.NoError(t, err)
	v.lookupIP = func(_ context.Context, host string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	v.dialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		d := &net.Dialer{Timeout: 5 * time.Second}
		return d.DialContext(ctx, network, srvURL.Host)
	}
	baseTr := srv.Client().Transport.(*http.Transport).Clone()
	baseTr.Proxy = nil
	baseTr.DialContext = v.safeDialContext
	baseTr.TLSClientConfig.InsecureSkipVerify = true // Test server cert is issued for example.com.
	v.httpClient = &http.Client{
		Transport: baseTr,
		Timeout:   5 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxVerifyRedirects {
				return ErrTooManyRedirect
			}
			_, err := v.validateAndBuildSafeURL(req.URL)
			return err
		},
	}
	return v
}

func TestExternalFileVerifier_URLAndSSRFChecks(t *testing.T) {
	v := NewExternalFileVerifier([]string{"cdn.example.com"}, 1024)

	t.Run("rejects http, credentials, non-443 port, and disallowed host", func(t *testing.T) {
		cases := []struct {
			rawURL string
			want   error
		}{
			{"http://github.com/org/repo/releases/download/v1/a.zip", ErrInvalidURL},
			{"https://user:pass@github.com/org/repo/a.zip", ErrInvalidURL},
			{"https://github.com:8443/org/repo/a.zip", ErrInvalidURL},
			{"https://evil.example/a.zip", ErrDisallowedHost},
			{"https://127.0.0.1/a.zip", ErrBlockedAddress},
			{"https://169.254.169.254/latest/meta-data", ErrBlockedAddress},
			{"https://10.0.0.1/a.zip", ErrBlockedAddress},
		}
		for _, tc := range cases {
			_, err := v.VerifyExternalFile(context.Background(), tc.rawURL, "")
			assert.ErrorIs(t, err, tc.want, tc.rawURL)
		}
	})

	t.Run("blocks loopback, private, link-local, CGNAT, and v4-mapped IPs on DNS resolve", func(t *testing.T) {
		blocked := []string{
			"127.0.0.1",
			"169.254.169.254",
			"10.0.0.1",
			"172.16.0.1",
			"192.168.1.1",
			"100.64.0.1",
			"::1",
			"::ffff:127.0.0.1",
			"fe80::1",
		}
		for _, ipStr := range blocked {
			v.lookupIP = func(_ context.Context, _ string) ([]netip.Addr, error) {
				return []netip.Addr{netip.MustParseAddr(ipStr)}, nil
			}
			_, err := v.safeDialContext(context.Background(), "tcp", "github.com:443")
			assert.ErrorIs(t, err, ErrBlockedAddress, "ip=%s", ipStr)
		}
	})

	t.Run("rejects private IP literals even when added to allowlist", func(t *testing.T) {
		vl := NewExternalFileVerifier([]string{"127.0.0.1", "169.254.169.254", "10.0.0.1"}, 1024)
		for _, host := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.1"} {
			_, err := vl.VerifyExternalFile(context.Background(), "https://"+host+"/file.zip", "")
			assert.ErrorIs(t, err, ErrBlockedAddress, host)
		}
	})

	t.Run("rejects path traversal and opaque URLs", func(t *testing.T) {
		bad := []string{
			"https://github.com/org/../secret",
			"https://github.com/org/%2e%2e/secret",
			"https://github.com/org/a\\b",
			"https://github.com/org/a@b",
			"https:opaque/path",
		}
		for _, raw := range bad {
			_, err := v.VerifyExternalFile(context.Background(), raw, "")
			assert.ErrorIs(t, err, ErrInvalidURL, raw)
		}
	})

	t.Run("validates thumbnail URL", func(t *testing.T) {
		assert.NoError(t, v.ValidateThumbnailURL("https://example.com/icon.png"))
		assert.ErrorIs(t, v.ValidateThumbnailURL("http://example.com/icon.png"), ErrInvalidURL)
		assert.ErrorIs(t, v.ValidateThumbnailURL("https://user@example.com/icon.png"), ErrInvalidURL)
		assert.ErrorIs(t, v.ValidateThumbnailURL("https://127.0.0.1/icon.png"), ErrBlockedAddress)
	})
}

func TestExternalFileVerifier_DownloadHashRedirectAndSize(t *testing.T) {
	payload := []byte("hello-mod-archive-payload")
	sum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(sum[:])

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mod.zip", "/My Mod.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/big.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
		case "/redirect-evil":
			http.Redirect(w, r, "https://evil.example/mod.zip", http.StatusFound)
		case "/redirect-loop":
			http.Redirect(w, r, "https://github.com/redirect-loop", http.StatusFound)
		case "/redirect-ok":
			http.Redirect(w, r, "https://objects.githubusercontent.com/mod.zip", http.StatusFound)
		case "/releases/download/v1.0.0/asset-from-url.bin":
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/0aa4affd-b611-4db9-8341-52eb92931368?sp=r", http.StatusFound)
		case "/releases/download/v1.0.0/NoHeader.dll":
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/11111111-2222-3333-4444-555555555555", http.StatusFound)
		case "/releases/download/v1.0.0/UnsafeHeader.dll":
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/22222222-3333-4444-5555-666666666666", http.StatusFound)
		case "/releases/download/v1.0.0/33333333-4444-5555-6666-777777777777":
			http.Redirect(w, r, "https://release-assets.githubusercontent.com/44444444-5555-6666-7777-888888888888", http.StatusFound)
		case "/0aa4affd-b611-4db9-8341-52eb92931368":
			w.Header().Set("Content-Disposition", `attachment; filename="ExtremeRoles.dll"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/11111111-2222-3333-4444-555555555555", "/44444444-5555-6666-7777-888888888888":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/22222222-3333-4444-5555-666666666666":
			w.Header().Set("Content-Disposition", `attachment; filename="../evil.dll"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	v := newTestVerifier(t, srv, nil, 1024)

	// Normal download computes SHA-256 and size accurately.
	vf, err := v.VerifyExternalFile(context.Background(), "https://github.com/mod.zip", "")
	require.NoError(t, err)
	assert.Equal(t, int64(len(payload)), vf.Size)
	assert.Equal(t, wantHash, vf.SHA256)
	assert.Equal(t, "mod.zip", vf.Filename)

	// Matching expected_sha256 (case-insensitive) succeeds.
	vf, err = v.VerifyExternalFile(context.Background(), "https://github.com/mod.zip", strings.ToUpper(wantHash))
	require.NoError(t, err)
	assert.Equal(t, wantHash, vf.SHA256)

	// Mismatched expected_sha256 is rejected.
	_, err = v.VerifyExternalFile(context.Background(), "https://github.com/mod.zip", strings.Repeat("0", 64))
	assert.ErrorIs(t, err, ErrSHA256Mismatch)

	// Invalid expected_sha256 format is rejected.
	_, err = v.VerifyExternalFile(context.Background(), "https://github.com/mod.zip", "not-hex")
	assert.ErrorIs(t, err, ErrInvalidSHA256)

	// Allowed redirect succeeds.
	vf, err = v.VerifyExternalFile(context.Background(), "https://github.com/redirect-ok", wantHash)
	require.NoError(t, err)
	assert.Equal(t, "mod.zip", vf.Filename)

	// Disallowed redirect host is rejected.
	_, err = v.VerifyExternalFile(context.Background(), "https://github.com/redirect-evil", "")
	assert.ErrorIs(t, err, ErrDisallowedHost)

	// Excessive redirects (>5) are rejected.
	_, err = v.VerifyExternalFile(context.Background(), "https://github.com/redirect-loop", "")
	assert.ErrorIs(t, err, ErrTooManyRedirect)

	// Oversized file is rejected.
	_, err = v.VerifyExternalFile(context.Background(), "https://github.com/big.zip", "")
	assert.ErrorIs(t, err, ErrFileTooLarge)

	// Percent-encoded filename passes safely.
	vf, err = v.VerifyExternalFile(context.Background(), "https://github.com/My%20Mod.zip", wantHash)
	require.NoError(t, err)
	assert.Equal(t, "My Mod.zip", vf.Filename)

	// GitHub-style UUID redirect prefers Content-Disposition filename over original URL basename.
	vf, err = v.VerifyExternalFile(context.Background(), "https://github.com/releases/download/v1.0.0/asset-from-url.bin", wantHash)
	require.NoError(t, err)
	assert.Equal(t, "ExtremeRoles.dll", vf.Filename)

	// UUID redirect without Content-Disposition falls back to original URL basename.
	vf, err = v.VerifyExternalFile(context.Background(), "https://github.com/releases/download/v1.0.0/NoHeader.dll", wantHash)
	require.NoError(t, err)
	assert.Equal(t, "NoHeader.dll", vf.Filename)

	// Unsafe Content-Disposition filename is ignored and falls back to original URL basename.
	vf, err = v.VerifyExternalFile(context.Background(), "https://github.com/releases/download/v1.0.0/UnsafeHeader.dll", wantHash)
	require.NoError(t, err)
	assert.Equal(t, "UnsafeHeader.dll", vf.Filename)

	// Both original and final URLs being UUIDs without a safe header fall back to downloaded_file.
	vf, err = v.VerifyExternalFile(context.Background(), "https://github.com/releases/download/v1.0.0/33333333-4444-5555-6666-777777777777", wantHash)
	require.NoError(t, err)
	assert.Equal(t, "downloaded_file", vf.Filename)
}
