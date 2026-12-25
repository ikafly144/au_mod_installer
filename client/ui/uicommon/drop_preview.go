package uicommon

import (
	"net/url"
	"path/filepath"
	"strings"
)

// DropPreviewKind identifies the type of supported payload currently being dragged over the window.
type DropPreviewKind int

const (
	DropPreviewNone DropPreviewKind = iota
	DropPreviewProfileArchive
	DropPreviewSharedProfileURI
	DropPreviewJoinGameURI
	DropPreviewArchiveURL
)

// DropPreview describes the currently hovered OLE drag-and-drop payload for overlay rendering.
type DropPreview struct {
	Kind   DropPreviewKind
	Detail string
}

// IsSupported reports whether this preview corresponds to a supported drop action.
func (p DropPreview) IsSupported() bool {
	return p.Kind != DropPreviewNone
}

// ResolveDroppedFiles inspects dropped file paths and returns the first supported .aupack archive path and preview.
func ResolveDroppedFiles(files []string) (archivePath string, preview DropPreview) {
	for _, file := range files {
		if strings.EqualFold(filepath.Ext(file), ".aupack") {
			return file, DropPreview{
				Kind:   DropPreviewProfileArchive,
				Detail: droppedFileBaseName(file),
			}
		}
	}
	return "", DropPreview{Kind: DropPreviewNone}
}

// ClassifyDroppedFiles inspects dropped file paths and returns a preview for the first supported file.
func ClassifyDroppedFiles(files []string) DropPreview {
	_, preview := ResolveDroppedFiles(files)
	return preview
}

// ResolveDroppedText inspects dropped text or URLs and returns the first supported archive path or URI and preview.
func ResolveDroppedText(text string) (archivePath string, uri string, preview DropPreview) {
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		token := strings.TrimSpace(line)
		if token == "" {
			continue
		}
		if path, ok := parseDroppedArchivePath(token); ok {
			return path, "", DropPreview{
				Kind:   DropPreviewProfileArchive,
				Detail: droppedFileBaseName(path),
			}
		}
		if parsedURI, ok := parseDroppedURI(token); ok {
			if p, supported := classifyDroppedURI(parsedURI); supported {
				return "", parsedURI, p
			}
		}
	}
	return "", "", DropPreview{Kind: DropPreviewNone}
}

// ClassifyDroppedText inspects dropped text or URLs and returns a preview for the first supported line.
func ClassifyDroppedText(text string) DropPreview {
	_, _, preview := ResolveDroppedText(text)
	return preview
}

const (
	dropEffectNone uint32 = 0
	dropEffectCopy uint32 = 1
	dropEffectLink uint32 = 4
)

func chooseDropEffect(allowed uint32, supported bool) uint32 {
	if !supported {
		return dropEffectNone
	}
	if allowed&dropEffectCopy != 0 {
		return dropEffectCopy
	}
	if allowed&dropEffectLink != 0 {
		return dropEffectLink
	}
	return dropEffectNone
}

func classifyDroppedURI(rawURI string) (DropPreview, bool) {
	u, err := url.Parse(rawURI)
	if err != nil {
		return DropPreview{Kind: DropPreviewNone}, false
	}
	switch {
	case strings.EqualFold(u.Scheme, "mod-of-us"):
		switch strings.ToLower(u.Host) {
		case "join_game":
			return DropPreview{Kind: DropPreviewJoinGameURI}, true
		case "profile":
			return DropPreview{Kind: DropPreviewSharedProfileURI}, true
		default:
			return DropPreview{Kind: DropPreviewNone}, false
		}
	case strings.EqualFold(u.Scheme, "http"), strings.EqualFold(u.Scheme, "https"):
		if u.Host == "" {
			return DropPreview{Kind: DropPreviewNone}, false
		}
		return DropPreview{
			Kind:   DropPreviewArchiveURL,
			Detail: u.Host,
		}, true
	default:
		return DropPreview{Kind: DropPreviewNone}, false
	}
}

func droppedFileBaseName(path string) string {
	trimmed := strings.TrimRight(strings.TrimSpace(path), `/\`)
	if trimmed == "" {
		return ""
	}
	idx := strings.LastIndexAny(trimmed, `/\`)
	if idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return trimmed
}

func parseDroppedArchivePath(token string) (string, bool) {
	token = normalizeDroppedToken(token)
	if token == "" {
		return "", false
	}
	if strings.HasPrefix(strings.ToLower(token), "http://") || strings.HasPrefix(strings.ToLower(token), "https://") {
		return "", false
	}

	if strings.HasPrefix(strings.ToLower(token), "file://") {
		u, err := url.Parse(token)
		if err != nil {
			return "", false
		}
		decodedPath := u.Path

		var candidate string
		switch {
		case u.Host != "" && !strings.EqualFold(u.Host, "localhost"):
			p := filepath.FromSlash(decodedPath)
			p = strings.TrimPrefix(p, `\`)
			candidate = `\\` + u.Host + `\` + p
		default:
			p := filepath.FromSlash(decodedPath)
			if len(p) >= 3 && p[0] == '\\' && p[2] == ':' {
				p = p[1:]
			}
			candidate = p
		}
		if strings.EqualFold(filepath.Ext(candidate), ".aupack") {
			if absPath, err := filepath.Abs(candidate); err == nil {
				return absPath, true
			}
			return candidate, true
		}
		return "", false
	}

	if !strings.EqualFold(filepath.Ext(token), ".aupack") {
		return "", false
	}
	if absPath, err := filepath.Abs(token); err == nil {
		return absPath, true
	}
	return token, true
}

func parseDroppedURI(token string) (string, bool) {
	token = normalizeDroppedToken(token)
	if token == "" {
		return "", false
	}
	u, err := url.Parse(token)
	if err != nil {
		return "", false
	}
	if !strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "mod-of-us") {
		return "", false
	}
	if u.Host == "" && !strings.EqualFold(u.Scheme, "mod-of-us") {
		return "", false
	}
	return u.String(), true
}

func normalizeDroppedToken(token string) string {
	token = strings.TrimSpace(strings.Trim(token, "\""))
	if len(token) >= 4 && strings.EqualFold(token[:4], "URL=") {
		token = strings.TrimSpace(token[4:])
	}
	return token
}
