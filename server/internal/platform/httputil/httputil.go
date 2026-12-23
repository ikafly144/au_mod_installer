package httputil

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

// HashIP produces a privacy-preserving deterministic HMAC-SHA256 hex digest of an IP address.
func HashIP(ip, salt string) string {
	trimmed := strings.TrimSpace(ip)
	if trimmed == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(salt))
	_, _ = mac.Write([]byte(trimmed))
	return hex.EncodeToString(mac.Sum(nil))
}

// ReadJSONLimited reads at most maxBytes from the request body and unmarshals JSON into dst.
// On failure it writes an appropriate 400 JSON response and returns false.
func ReadJSONLimited(ctx *gin.Context, maxBytes int64, dst any) bool {
	bodyBytes, err := io.ReadAll(io.LimitReader(ctx.Request.Body, maxBytes+1))
	if err != nil {
		WriteError(ctx, http.StatusBadRequest, "", "failed to read request body")
		return false
	}
	if int64(len(bodyBytes)) > maxBytes {
		WriteError(ctx, http.StatusBadRequest, "", "request body too large")
		return false
	}
	if err := json.Unmarshal(bodyBytes, dst); err != nil {
		WriteError(ctx, http.StatusBadRequest, "", "invalid json body")
		return false
	}
	return true
}

// WriteError writes a standardized JSON error response.
func WriteError(ctx *gin.Context, status int, code, message string) {
	ctx.JSON(status, rest.APIErrorResponse{
		Error: message,
		Code:  code,
	})
}
