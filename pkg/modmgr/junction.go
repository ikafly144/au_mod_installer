package modmgr

import (
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"
)

const (
	// GameDataDirName is the Unity data directory name next to Among Us.exe.
	GameDataDirName = "Among Us_Data"

	ioReparseTagMountPoint       uint32 = 0xA0000003
	mountPointHeaderSize                = 16
	mountPointSubHeaderSize             = 8
	maximumReparseDataBufferSize        = 16 * 1024
)

func cleanWindowsReparseInput(targetPath string) string {
	p := strings.TrimSpace(targetPath)
	p = strings.ReplaceAll(p, "/", `\`)
	switch {
	case hasFoldPrefix(p, `\\?\UNC\`):
		p = `\\` + p[len(`\\?\UNC\`):]
	case hasFoldPrefix(p, `\??\UNC\`):
		p = `\\` + p[len(`\??\UNC\`):]
	case strings.HasPrefix(p, `\\?\`):
		p = p[len(`\\?\`):]
	case strings.HasPrefix(p, `\??\`):
		p = p[len(`\??\`):]
	}
	return trimTrailingBackslashesExceptRoot(p)
}

func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func trimTrailingBackslashesExceptRoot(p string) string {
	for len(p) > 1 && p[len(p)-1] == '\\' {
		// Preserve drive root such as "C:\".
		if len(p) == 3 && p[1] == ':' && isASCIILetter(p[0]) {
			break
		}
		p = p[:len(p)-1]
	}
	return p
}

func isASCIILetter(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// encodeMountPointReparseData encodes a Windows REPARSE_DATA_BUFFER for an NTFS
// directory junction (IO_REPARSE_TAG_MOUNT_POINT). The MountPointReparseBuffer
// header is 16 bytes (unlike SymbolicLinkReparseBuffer which has a 4-byte Flags field).
func encodeMountPointReparseData(targetPath string) ([]byte, error) {
	printName := cleanWindowsReparseInput(targetPath)
	if printName == "" {
		return nil, fmt.Errorf("junction target path is empty")
	}

	var subName string
	if strings.HasPrefix(printName, `\\`) {
		subName = `\??\UNC\` + strings.TrimPrefix(printName, `\\`)
	} else {
		subName = `\??\` + printName
	}

	subUTF16 := utf16.Encode([]rune(subName))
	printUTF16 := utf16.Encode([]rune(printName))
	subLenBytes := len(subUTF16) * 2
	printLenBytes := len(printUTF16) * 2

	reparseDataLen := mountPointSubHeaderSize + (subLenBytes + 2) + (printLenBytes + 2)
	totalLen := mountPointSubHeaderSize + reparseDataLen
	if totalLen > maximumReparseDataBufferSize {
		return nil, fmt.Errorf("junction target path exceeds maximum reparse buffer size (%d > %d)", totalLen, maximumReparseDataBufferSize)
	}

	buf := make([]byte, totalLen)
	binary.LittleEndian.PutUint32(buf[0:4], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(reparseDataLen))
	binary.LittleEndian.PutUint16(buf[6:8], 0) // Reserved
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	binary.LittleEndian.PutUint16(buf[10:12], uint16(subLenBytes))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(subLenBytes+2))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(printLenBytes))

	offset := mountPointHeaderSize
	for _, r := range subUTF16 {
		binary.LittleEndian.PutUint16(buf[offset:offset+2], r)
		offset += 2
	}
	offset += 2 // NUL terminator for SubstituteName
	for _, r := range printUTF16 {
		binary.LittleEndian.PutUint16(buf[offset:offset+2], r)
		offset += 2
	}
	// Trailing 2 bytes are already zero (NUL terminator for PrintName).

	return buf, nil
}

// decodeMountPointReparseData decodes the SubstituteName target from a Windows
// REPARSE_DATA_BUFFER and validates that it is an IO_REPARSE_TAG_MOUNT_POINT.
func decodeMountPointReparseData(buf []byte) (string, error) {
	if len(buf) < mountPointHeaderSize {
		return "", fmt.Errorf("reparse data buffer too short: %d bytes", len(buf))
	}
	tag := binary.LittleEndian.Uint32(buf[0:4])
	if tag != ioReparseTagMountPoint {
		return "", fmt.Errorf("unexpected reparse tag: 0x%08x", tag)
	}

	subOffset := int(binary.LittleEndian.Uint16(buf[8:10]))
	subLen := int(binary.LittleEndian.Uint16(buf[10:12]))
	if subLen <= 0 || subLen%2 != 0 || subOffset%2 != 0 {
		return "", fmt.Errorf("invalid mount point substitute name bounds: offset=%d length=%d", subOffset, subLen)
	}

	start := mountPointHeaderSize + subOffset
	end := start + subLen
	if end > len(buf) {
		return "", fmt.Errorf("mount point substitute name exceeds buffer: end=%d buffer=%d", end, len(buf))
	}

	units := make([]uint16, subLen/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(buf[start+i*2 : start+i*2+2])
	}
	raw := string(utf16.Decode(units))
	return cleanWindowsReparseInput(raw), nil
}

func normalizeWindowsPathForCompare(p string) string {
	return strings.ToLower(cleanWindowsReparseInput(p))
}
