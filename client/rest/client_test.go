package rest

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/common/rest"
)

func TestNewClientDefaultTimeout(t *testing.T) {
	c := NewClient("http://localhost")
	require.NotNil(t, c.HTTPClient)
	assert.Equal(t, defaultHTTPTimeout, c.HTTPClient.Timeout)
}

func TestGetHealthStatus_APIVersionDeprecated(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"error":"API version v1 is no longer supported","code":"` + rest.ErrorCodeAPIVersionDeprecated + `","deprecated_version":"v1","latest_version":"v2"}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	_, err := c.GetHealthStatus()
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrAPIVersionDeprecated)

	var statusErr *HTTPStatusError
	require.ErrorAs(t, err, &statusErr)
	assert.Equal(t, http.StatusGone, statusErr.StatusCode)
	assert.Equal(t, rest.ErrorCodeAPIVersionDeprecated, statusErr.Code)
	assert.Equal(t, "v2", statusErr.LatestVersion)
}

func TestGetHealthStatus_OtherGoneError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusGone)
		_, _ = w.Write([]byte(`{"error":"session expired"}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL)
	_, err := c.GetHealthStatus()
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrAPIVersionDeprecated)
}
