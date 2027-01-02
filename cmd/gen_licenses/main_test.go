package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseTemplateReport(t *testing.T) {
	input := "\n" +
		"github.com/example/a\thttps://github.com\\example\\a\\blob\\main\\LICENSE\tMIT\tC:\\Users\\runner\\go\\pkg\\mod\\github.com\\example\\a@v1.0.0\\LICENSE\r\n" +
		"github.com/example/b\thttps://github.com/example/b/LICENSE\tApache-2.0\t\n" +
		"\n"

	entries, err := parseTemplateReport(input)
	if err != nil {
		t.Fatalf("parseTemplateReport returned unexpected error: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	if entries[0].Name != "github.com/example/a" {
		t.Errorf("unexpected name: %q", entries[0].Name)
	}
	if entries[0].LicenseURL != "https://github.com/example/a/blob/main/LICENSE" {
		t.Errorf("expected backslashes normalized in URL, got %q", entries[0].LicenseURL)
	}
	if entries[0].LicenseName != "MIT" {
		t.Errorf("unexpected license name: %q", entries[0].LicenseName)
	}
	if entries[0].LicensePath != `C:\Users\runner\go\pkg\mod\github.com\example\a@v1.0.0\LICENSE` {
		t.Errorf("expected LicensePath to preserve OS path separators, got %q", entries[0].LicensePath)
	}

	if entries[1].LicensePath != "" {
		t.Errorf("expected empty LicensePath, got %q", entries[1].LicensePath)
	}
}

func TestParseTemplateReport_InvalidLine(t *testing.T) {
	if _, err := parseTemplateReport("only\tthree\tfields\n"); err == nil {
		t.Fatal("expected error for line with fewer than 4 tab-separated fields")
	}
}

func TestBuildFingerprint_DeterministicAndSensitive(t *testing.T) {
	baseLicense := []byte("GPL-3.0")
	h1 := buildFingerprint("example.com/app", "windows", true, []string{
		"mod/b@v2.0.0",
		"",
		"mod/a@v1.0.0",
		"mod/b@v2.0.0",
	}, baseLicense)
	h2 := buildFingerprint("example.com/app", "windows", true, []string{
		"mod/a@v1.0.0",
		"mod/b@v2.0.0",
	}, baseLicense)

	if h1 != h2 {
		t.Fatalf("expected deterministic hash regardless of order/duplicates/blanks: %s != %s", h1, h2)
	}

	cases := []struct {
		name    string
		target  string
		goos    string
		cgo     bool
		modules []string
		license []byte
	}{
		{"target changed", "example.com/other", "windows", true, []string{"mod/a@v1.0.0", "mod/b@v2.0.0"}, baseLicense},
		{"goos changed", "example.com/app", "linux", true, []string{"mod/a@v1.0.0", "mod/b@v2.0.0"}, baseLicense},
		{"cgo changed", "example.com/app", "windows", false, []string{"mod/a@v1.0.0", "mod/b@v2.0.0"}, baseLicense},
		{"module added", "example.com/app", "windows", true, []string{"mod/a@v1.0.0", "mod/b@v2.0.0", "mod/c@v0.1.0"}, baseLicense},
		{"module version changed", "example.com/app", "windows", true, []string{"mod/a@v1.0.0", "mod/b@v2.0.1"}, baseLicense},
		{"license changed", "example.com/app", "windows", true, []string{"mod/a@v1.0.0", "mod/b@v2.0.0"}, []byte("MIT")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := buildFingerprint(tc.target, tc.goos, tc.cgo, tc.modules, tc.license)
			if got == h1 {
				t.Errorf("expected fingerprint to differ when %s", tc.name)
			}
		})
	}
}

func TestShouldSkipGeneration(t *testing.T) {
	dir := t.TempDir()
	outPath := filepath.Join(dir, "licenses.json")
	fpPath := fingerprintPath(outPath)

	if shouldSkipGeneration(outPath, fpPath, "abc", "abc") {
		t.Error("expected false when output and fingerprint files do not exist")
	}

	if err := os.WriteFile(outPath, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if shouldSkipGeneration(outPath, fpPath, "abc", "abc") {
		t.Error("expected false when fingerprint file does not exist")
	}

	if err := os.WriteFile(fpPath, []byte("abc\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !shouldSkipGeneration(outPath, fpPath, "abc", "abc\n") {
		t.Error("expected true when output and fingerprint exist and hashes match")
	}
	if shouldSkipGeneration(outPath, fpPath, "def", "abc\n") {
		t.Error("expected false when hashes differ")
	}
	if shouldSkipGeneration(outPath, fpPath, "", "abc\n") {
		t.Error("expected false when current hash is empty")
	}

	if err := os.WriteFile(outPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if shouldSkipGeneration(outPath, fpPath, "abc", "abc\n") {
		t.Error("expected false when output file is empty")
	}
}
