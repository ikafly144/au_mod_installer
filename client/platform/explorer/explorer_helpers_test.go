package explorer

import (
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func TestBuildDialogFilterUTF16(t *testing.T) {
	got := buildDialogFilterUTF16("Archive", "*.aupack")
	if len(got) < 2 {
		t.Fatalf("expected double-NUL terminated filter, got len=%d", len(got))
	}
	if got[len(got)-1] != 0 || got[len(got)-2] != 0 {
		t.Fatalf("filter does not end with double NUL: %v", got)
	}
	decoded := string(utf16.Decode(got))
	want := "Archive (*.aupack)\x00*.aupack\x00\x00"
	if decoded != want {
		t.Fatalf("decoded filter = %q, want %q", decoded, want)
	}
}

func TestUTF16BufferToString(t *testing.T) {
	buf := make([]uint16, 16)
	copy(buf, utf16.Encode([]rune("test.aupack")))
	if got := utf16BufferToString(buf); got != "test.aupack" {
		t.Fatalf("utf16BufferToString() = %q, want %q", got, "test.aupack")
	}
	if got := utf16BufferToString([]uint16{0, 'a'}); got != "" {
		t.Fatalf("utf16BufferToString(leading NUL) = %q, want empty", got)
	}
}

func TestValidateFolderPath(t *testing.T) {
	if _, err := validateFolderPath(""); err == nil {
		t.Fatal("expected error for empty path")
	}

	dir := t.TempDir()
	got, err := validateFolderPath(dir)
	if err != nil {
		t.Fatalf("validateFolderPath(valid dir) error = %v", err)
	}
	want, _ := filepath.Abs(filepath.Clean(dir))
	if got != want {
		t.Fatalf("validateFolderPath() = %q, want %q", got, want)
	}

	filePath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(filePath, []byte("ok"), 0600); err != nil {
		t.Fatalf("failed to write sample file: %v", err)
	}
	if _, err := validateFolderPath(filePath); err == nil {
		t.Fatal("expected error for non-directory file path")
	}

	if _, err := validateFolderPath(filepath.Join(dir, "does-not-exist")); err == nil {
		t.Fatal("expected error for non-existent path")
	}
}
