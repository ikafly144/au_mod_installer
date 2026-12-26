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

func TestShouldRunFileDialogInline(t *testing.T) {
	tests := []struct {
		name      string
		ownerHWND uintptr
		curTID    uint32
		ownerTID  uint32
		want      bool
	}{
		{name: "same thread with valid owner", ownerHWND: 0x1234, curTID: 42, ownerTID: 42, want: true},
		{name: "different thread", ownerHWND: 0x1234, curTID: 42, ownerTID: 99, want: false},
		{name: "zero owner HWND", ownerHWND: 0, curTID: 42, ownerTID: 42, want: false},
		{name: "zero owner thread ID", ownerHWND: 0x1234, curTID: 42, ownerTID: 0, want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldRunFileDialogInline(tc.ownerHWND, tc.curTID, tc.ownerTID); got != tc.want {
				t.Fatalf("shouldRunFileDialogInline(%#x, %d, %d) = %v, want %v", tc.ownerHWND, tc.curTID, tc.ownerTID, got, tc.want)
			}
		})
	}
}

func TestCopyUTF16Buffer(t *testing.T) {
	// Empty destination must not panic.
	copyUTF16Buffer(nil, utf16.Encode([]rune("abc")))

	dst := make([]uint16, 16)
	src := utf16.Encode([]rune("hello.aupack"))
	copyUTF16Buffer(dst, src)
	if got := utf16BufferToString(dst); got != "hello.aupack" {
		t.Fatalf("copyUTF16Buffer(short) = %q, want %q", got, "hello.aupack")
	}
	if dst[len(src)] != 0 {
		t.Fatalf("expected NUL terminator at index %d, got %d", len(src), dst[len(src)])
	}

	// Oversized source must be truncated and guaranteed NUL-terminated at dst[len(dst)-1].
	small := make([]uint16, 6)
	for i := range small {
		small[i] = 0xFFFF
	}
	copyUTF16Buffer(small, utf16.Encode([]rune("abcdefghij")))
	if small[len(small)-1] != 0 {
		t.Fatalf("expected NUL terminator at last index, got %#x", small[len(small)-1])
	}
	if got := utf16BufferToString(small); got != "abcde" {
		t.Fatalf("copyUTF16Buffer(truncated) = %q, want %q", got, "abcde")
	}

	// Truncating between a UTF-16 surrogate pair must strip the unpaired high surrogate.
	surrDst := make([]uint16, 4)
	copyUTF16Buffer(surrDst, utf16.Encode([]rune("ab😀")))
	if surrDst[2] != 0 {
		t.Fatalf("expected NUL terminator at index 2 after stripping high surrogate, got %#x", surrDst[2])
	}
	if got := utf16BufferToString(surrDst); got != "ab" {
		t.Fatalf("copyUTF16Buffer(surrogate boundary) = %q, want %q", got, "ab")
	}
}
