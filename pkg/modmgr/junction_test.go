package modmgr

import (
	"encoding/binary"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMountPointReparseData_RoundTrip(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "standard local path",
			input: `C:\Program Files (x86)\Steam\steamapps\common\Among Us\Among Us_Data`,
			want:  `C:\Program Files (x86)\Steam\steamapps\common\Among Us\Among Us_Data`,
		},
		{
			name:  "japanese unicode and spaces",
			input: `D:\ゲーム\Among Us\Among Us_Data`,
			want:  `D:\ゲーム\Among Us\Among Us_Data`,
		},
		{
			name:  "unc path",
			input: `\\fileserver\games\Among Us\Among Us_Data`,
			want:  `\\fileserver\games\Among Us\Among Us_Data`,
		},
		{
			name:  "extended local prefix stripped",
			input: `\\?\C:\Steam\Among Us\Among Us_Data\`,
			want:  `C:\Steam\Among Us\Among Us_Data`,
		},
		{
			name:  "extended unc prefix stripped",
			input: `\\?\UNC\fileserver\share\Among Us_Data`,
			want:  `\\fileserver\share\Among Us_Data`,
		},
		{
			name:  "drive root preserved",
			input: `C:\`,
			want:  `C:\`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf, err := encodeMountPointReparseData(tc.input)
			require.NoError(t, err)
			require.GreaterOrEqual(t, len(buf), mountPointHeaderSize)
			assert.Equal(t, ioReparseTagMountPoint, binary.LittleEndian.Uint32(buf[0:4]))

			got, err := decodeMountPointReparseData(buf)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestMountPointReparseData_Errors(t *testing.T) {
	_, err := encodeMountPointReparseData("   ")
	require.Error(t, err)

	_, err = encodeMountPointReparseData(`C:\` + strings.Repeat("a", maximumReparseDataBufferSize))
	require.Error(t, err)

	_, err = decodeMountPointReparseData(make([]byte, 8))
	require.Error(t, err)

	// Symbolic link tag (0xA000000C) must be rejected.
	symlinkBuf := make([]byte, mountPointHeaderSize+4)
	binary.LittleEndian.PutUint32(symlinkBuf[0:4], 0xA000000C)
	_, err = decodeMountPointReparseData(symlinkBuf)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unexpected reparse tag")

	// Out-of-bounds substitute name length must be rejected.
	oobBuf := make([]byte, mountPointHeaderSize+4)
	binary.LittleEndian.PutUint32(oobBuf[0:4], ioReparseTagMountPoint)
	binary.LittleEndian.PutUint16(oobBuf[8:10], 0)
	binary.LittleEndian.PutUint16(oobBuf[10:12], 100)
	_, err = decodeMountPointReparseData(oobBuf)
	require.Error(t, err)
}

func TestNormalizeWindowsPathForCompare(t *testing.T) {
	a := normalizeWindowsPathForCompare(`\\?\C:/Program Files/Among Us/Among Us_Data\`)
	b := normalizeWindowsPathForCompare(`\??\c:\program files\among us\among us_data`)
	assert.Equal(t, a, b)

	u1 := normalizeWindowsPathForCompare(`\\?\UNC\Server\Share\Among Us_Data\`)
	u2 := normalizeWindowsPathForCompare(`\??\UNC\server\share\Among Us_Data`)
	assert.Equal(t, u1, u2)
}
