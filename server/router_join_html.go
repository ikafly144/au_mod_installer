package main

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"log/slog"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

func combinePath(parts ...string) string {
	buf := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || p == "/" {
			continue
		}
		buf = append(buf, strings.Trim(p, "/"))
	}
	if len(buf) == 0 {
		return "/"
	}
	return "/" + strings.Join(buf, "/")
}

func absoluteURL(ctx *gin.Context, path string, trustProxyHeaders bool) string {
	scheme := "http"
	if trustProxyHeaders {
		if proto := strings.ToLower(strings.TrimSpace(ctx.GetHeader("X-Forwarded-Proto"))); proto == "http" || proto == "https" {
			scheme = proto
		} else if ctx.Request.TLS != nil {
			scheme = "https"
		}
	} else if ctx.Request.TLS != nil {
		scheme = "https"
	}
	host := ctx.Request.Host
	return fmt.Sprintf("%s://%s%s", scheme, host, path)
}

func buildJoinGameDeepLink(schemaVersion, serverBase, sessionID, errorType string) string {
	if schemaVersion == "" {
		schemaVersion = rest.APIVersionLatest
	}
	values := make(url.Values)
	values.Set("server", serverBase)
	if errorType != "" {
		values.Set("error_type", errorType)
	}
	return "mod-of-us://join_game/" + schemaVersion + "/" + url.PathEscape(sessionID) + "?" + values.Encode()
}

//go:embed templates/join_game.tmpl
var joinGameTemplateFS embed.FS

var joinGameTemplate = template.Must(template.ParseFS(joinGameTemplateFS, "templates/join_game.tmpl"))

const launcherReleaseURL = "https://github.com/ikafly144/au_mod_installer/releases/latest"

type joinGameData struct {
	Status     string
	Message    string
	DeepLink   template.URL
	ReleaseURL template.URL
}

func joinGameHTML(message, deepLink string, success bool) string {
	status := "参加リンクを開いています..."
	if !success {
		status = "参加リンクを開けませんでした。"
	}
	data := joinGameData{
		Status:     status,
		Message:    message,
		DeepLink:   template.URL(deepLink),
		ReleaseURL: template.URL(launcherReleaseURL),
	}
	var buf bytes.Buffer
	if err := joinGameTemplate.Execute(&buf, data); err != nil {
		slog.Error("failed to execute join game template", "error", err)
		return ""
	}
	return buf.String()
}
