package uicommon

import "testing"

func TestClassifyDroppedFiles(t *testing.T) {
	tests := []struct {
		name       string
		files      []string
		wantKind   DropPreviewKind
		wantDetail string
	}{
		{
			name:       "single aupack file",
			files:      []string{`C:\Users\player\Downloads\town-of-host.aupack`},
			wantKind:   DropPreviewProfileArchive,
			wantDetail: "town-of-host.aupack",
		},
		{
			name:       "mixed files picks first aupack",
			files:      []string{`C:\Users\player\image.png`, `/tmp/mods/Sample.AUPACK`},
			wantKind:   DropPreviewProfileArchive,
			wantDetail: "Sample.AUPACK",
		},
		{
			name:       "unsupported files",
			files:      []string{`C:\Users\player\notes.txt`, `C:\Users\player\archive.zip`},
			wantKind:   DropPreviewNone,
			wantDetail: "",
		},
		{
			name:       "empty file list",
			files:      nil,
			wantKind:   DropPreviewNone,
			wantDetail: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyDroppedFiles(tc.files)
			if got.Kind != tc.wantKind {
				t.Fatalf("Kind = %v, want %v", got.Kind, tc.wantKind)
			}
			if got.Detail != tc.wantDetail {
				t.Fatalf("Detail = %q, want %q", got.Detail, tc.wantDetail)
			}
		})
	}
}

func TestClassifyDroppedText(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		wantKind   DropPreviewKind
		wantDetail string
	}{
		{
			name:       "mod-of-us join_game uri",
			text:       "mod-of-us://join_game/v2/session123?server=https://example.com",
			wantKind:   DropPreviewJoinGameURI,
			wantDetail: "",
		},
		{
			name:       "mod-of-us profile uri",
			text:       "mod-of-us://profile/v2/encodedPayload",
			wantKind:   DropPreviewSharedProfileURI,
			wantDetail: "",
		},
		{
			name:       "unknown mod-of-us host is unsupported",
			text:       "mod-of-us://unknown/path",
			wantKind:   DropPreviewNone,
			wantDetail: "",
		},
		{
			name:       "https archive url",
			text:       "https://cdn.example.com/packs/sample.aupack",
			wantKind:   DropPreviewArchiveURL,
			wantDetail: "cdn.example.com",
		},
		{
			name:       "url prefix stripped",
			text:       "URL=https://example.org/pack.aupack",
			wantKind:   DropPreviewArchiveURL,
			wantDetail: "example.org",
		},
		{
			name:       "file uri pointing to aupack",
			text:       "file:///C:/Users/player/my%20pack.aupack",
			wantKind:   DropPreviewProfileArchive,
			wantDetail: "my pack.aupack",
		},
		{
			name:       "file uri does not double unescape percent-encoded name",
			text:       "file:///C:/Users/player/my%2520pack.aupack",
			wantKind:   DropPreviewProfileArchive,
			wantDetail: "my%20pack.aupack",
		},
		{
			name:       "plain local path pointing to aupack",
			text:       `C:\Users\player\pack.aupack`,
			wantKind:   DropPreviewProfileArchive,
			wantDetail: "pack.aupack",
		},
		{
			name:       "multiline text skips unsupported mod-of-us uri",
			text:       "mod-of-us://unknown/path\r\nhttps://example.org/pack.aupack\r\n",
			wantKind:   DropPreviewArchiveURL,
			wantDetail: "example.org",
		},
		{
			name:       "multiline text picks first supported token",
			text:       "hello world\r\nmod-of-us://join_game/v2/abc?server=https://example.com\r\n",
			wantKind:   DropPreviewJoinGameURI,
			wantDetail: "",
		},
		{
			name:       "plain text is unsupported",
			text:       "just some plain text",
			wantKind:   DropPreviewNone,
			wantDetail: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyDroppedText(tc.text)
			if got.Kind != tc.wantKind {
				t.Fatalf("Kind = %v, want %v", got.Kind, tc.wantKind)
			}
			if got.Detail != tc.wantDetail {
				t.Fatalf("Detail = %q, want %q", got.Detail, tc.wantDetail)
			}
		})
	}
}

func TestResolveDroppedFilesAndText(t *testing.T) {
	archivePath, preview := ResolveDroppedFiles([]string{`C:\tmp\note.txt`, `C:\tmp\pack.aupack`})
	if archivePath != `C:\tmp\pack.aupack` || preview.Kind != DropPreviewProfileArchive {
		t.Fatalf("ResolveDroppedFiles mixed = (%q, %+v), want pack.aupack archive", archivePath, preview)
	}
	archivePath, preview = ResolveDroppedFiles([]string{`C:\tmp\note.txt`})
	if archivePath != "" || preview.IsSupported() {
		t.Fatalf("ResolveDroppedFiles unsupported = (%q, %+v), want empty/none", archivePath, preview)
	}

	arch, uri, preview := ResolveDroppedText("mod-of-us://unknown/path\nhttps://example.org/pack.aupack")
	if arch != "" || uri != "https://example.org/pack.aupack" || preview.Kind != DropPreviewArchiveURL || preview.Detail != "example.org" {
		t.Fatalf("ResolveDroppedText = (%q, %q, %+v), want https://example.org/pack.aupack", arch, uri, preview)
	}
}

func TestChooseDropEffect(t *testing.T) {
	const move uint32 = 2
	tests := []struct {
		name      string
		allowed   uint32
		supported bool
		want      uint32
	}{
		{name: "supported copy preferred", allowed: dropEffectCopy | dropEffectLink, supported: true, want: dropEffectCopy},
		{name: "supported link only", allowed: dropEffectLink, supported: true, want: dropEffectLink},
		{name: "supported move only rejected", allowed: move, supported: true, want: dropEffectNone},
		{name: "unsupported rejected even with copy", allowed: dropEffectCopy | dropEffectLink, supported: false, want: dropEffectNone},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := chooseDropEffect(tc.allowed, tc.supported); got != tc.want {
				t.Fatalf("chooseDropEffect(%d, %v) = %d, want %d", tc.allowed, tc.supported, got, tc.want)
			}
		})
	}
}
