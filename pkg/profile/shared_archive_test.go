package profile

import (
	"archive/zip"
	"bytes"
	"encoding/json/v2"
	"errors"
	"testing"
	"time"

	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeSharedArchive(t *testing.T) {
	updatedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	source := SharedProfile{
		ID:          uuid.New(),
		Name:        "Shared",
		Author:      "tester",
		Description: "desc",
		ModVersions: map[string]string{
			"mod-a": "1.0.0",
		},
		UpdatedAt: updatedAt,
	}
	icon := []byte{0x89, 0x50, 0x4e, 0x47}

	archive, err := buildProfileArchive(t, source, icon, "/mod-of-us.profile.json", "/icon.png")
	require.NoError(t, err)

	decoded, decodedIcon, err := decodeSharedArchiveBytes(archive)
	require.NoError(t, err)
	require.NotNil(t, decoded)
	assert.Equal(t, source.ID, decoded.ID)
	assert.Equal(t, source.Name, decoded.Name)
	assert.Equal(t, source.Author, decoded.Author)
	assert.Equal(t, source.Description, decoded.Description)
	assert.Equal(t, source.ModVersions, decoded.ModVersions)
	assert.True(t, source.UpdatedAt.Equal(decoded.UpdatedAt))
	assert.Equal(t, icon, decodedIcon)
}

func TestDecodeSharedArchive_WithoutIcon(t *testing.T) {
	source := SharedProfile{
		ID:   uuid.New(),
		Name: "No icon",
	}
	archive, err := buildProfileArchive(t, source, nil, "mod-of-us.profile.json", "")
	require.NoError(t, err)

	decoded, decodedIcon, err := decodeSharedArchiveBytes(archive)
	require.NoError(t, err)
	require.NotNil(t, decoded)
	assert.Equal(t, source.ID, decoded.ID)
	assert.Nil(t, decodedIcon)
}

func TestDecodeSharedArchive_MissingSharedProfile(t *testing.T) {
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	w, err := zw.Create(SharedArchiveProfilePath)
	require.NoError(t, err)
	_, err = w.Write([]byte(`{"not_sharedprofile":{}}`))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	decoded, icon, err := decodeSharedArchiveBytes(buf.Bytes())
	require.Error(t, err)
	assert.Nil(t, decoded)
	assert.Nil(t, icon)
}

func TestDecodeSharedArchive_EmptyReader(t *testing.T) {
	decoded, icon, err := decodeSharedArchiveBytes(nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to open profile archive")
	assert.Nil(t, decoded)
	assert.Nil(t, icon)
}

func TestDecodeSharedArchive_NilReader(t *testing.T) {
	decoded, icon, err := DecodeSharedArchive(nil, 0)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "archive reader is nil")
	assert.Nil(t, decoded)
	assert.Nil(t, icon)
}

func TestEncodeDecodeSharedArchive_V2(t *testing.T) {
	updatedAt := time.Date(2026, time.January, 2, 3, 4, 5, 0, time.UTC)
	source := SharedProfile{
		ID:          uuid.New(),
		Name:        "SharedV2",
		Author:      "tester",
		Description: "desc",
		ModVersions: map[string]string{
			"mod-a":       "1.0.0",
			"lobby-utils": "v1.5.2",
		},
		Features:        []ProfileFeature{FeatureLauncherFeatures, FeatureLauncherFeatures},
		LauncherVersion: "1.2.3",
		UpdatedAt:       updatedAt,
	}
	icon := []byte{0x89, 0x50, 0x4e, 0x47}

	archive, err := EncodeSharedArchive(source, icon)
	require.NoError(t, err)

	// Verify raw envelope uses schema_version=2 and profile key without legacy sharedprofile key.
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	require.NoError(t, err)
	var rawDoc map[string]any
	for _, f := range zr.File {
		if f.Name == SharedArchiveProfilePath {
			data, readErr := readZipEntryLimited(f, maxSharedArchiveProfileSize)
			require.NoError(t, readErr)
			require.NoError(t, json.Unmarshal(data, &rawDoc))
		}
	}
	assert.Equal(t, float64(SharedProfileSchemaV2), rawDoc["schema_version"])
	assert.Contains(t, rawDoc, "profile")
	assert.NotContains(t, rawDoc, "sharedprofile")

	decoded, decodedIcon, err := decodeSharedArchiveBytes(archive)
	require.NoError(t, err)
	require.NotNil(t, decoded)
	assert.Equal(t, SharedProfileSchemaV2, decoded.SchemaVersion)
	assert.Equal(t, source.ID, decoded.ID)
	assert.Equal(t, source.Name, decoded.Name)
	assert.Equal(t, source.Author, decoded.Author)
	assert.Equal(t, source.Description, decoded.Description)
	assert.Equal(t, map[string]string{"mod-a": "1.0.0"}, decoded.ModVersions)
	assert.Equal(t, []ProfileFeature{FeatureLauncherFeatures}, decoded.Features)
	assert.Equal(t, "1.2.3", decoded.LauncherVersion)
	assert.True(t, source.UpdatedAt.Equal(decoded.UpdatedAt))
	assert.Equal(t, icon, decodedIcon)
}

func TestDecodeSharedArchive_V1Migration(t *testing.T) {
	t.Run("with lobby-utils enables launcher_features", func(t *testing.T) {
		source := SharedProfile{
			ID:          uuid.New(),
			Name:        "LegacyOn",
			ModVersions: map[string]string{"mod-a": "1.0.0", "lobby-utils": "v1.5.2"},
		}
		archive, err := buildProfileArchive(t, source, nil, "mod-of-us.profile.json", "")
		require.NoError(t, err)

		decoded, _, err := decodeSharedArchiveBytes(archive)
		require.NoError(t, err)
		assert.Equal(t, SharedProfileSchemaV1, decoded.SchemaVersion)
		assert.Equal(t, []ProfileFeature{FeatureLauncherFeatures}, decoded.Features)
		assert.Equal(t, map[string]string{"mod-a": "1.0.0"}, decoded.ModVersions)
	})

	t.Run("without lobby-utils explicitly disables features", func(t *testing.T) {
		source := SharedProfile{
			ID:          uuid.New(),
			Name:        "LegacyOff",
			ModVersions: map[string]string{"mod-a": "1.0.0"},
		}
		archive, err := buildProfileArchive(t, source, nil, "mod-of-us.profile.json", "")
		require.NoError(t, err)

		decoded, _, err := decodeSharedArchiveBytes(archive)
		require.NoError(t, err)
		assert.Equal(t, SharedProfileSchemaV1, decoded.SchemaVersion)
		assert.NotNil(t, decoded.Features)
		assert.Empty(t, decoded.Features)
		assert.False(t, decoded.IsLobbyUtilsEnabled())
	})
}

func TestDecodeSharedArchive_UnsupportedSchemaVersion(t *testing.T) {
	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)
	w, err := zw.Create(SharedArchiveProfilePath)
	require.NoError(t, err)
	_, err = w.Write([]byte(`{"schema_version":3,"profile":{}}`))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	decoded, icon, err := decodeSharedArchiveBytes(buf.Bytes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unsupported shared profile schema version: 3")
	assert.Nil(t, decoded)
	assert.Nil(t, icon)
}

func TestDecodeSharedArchive_ReaderError(t *testing.T) {
	decoded, icon, err := DecodeSharedArchive(errorReaderAt{}, 1024)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "readat failed")
	assert.Nil(t, decoded)
	assert.Nil(t, icon)
}

type errorReaderAt struct{}

func (errorReaderAt) ReadAt(_ []byte, _ int64) (int, error) {
	return 0, errors.New("readat failed")
}

func decodeSharedArchiveBytes(data []byte) (*SharedProfile, []byte, error) {
	return DecodeSharedArchive(bytes.NewReader(data), int64(len(data)))
}

func buildProfileArchive(t *testing.T, shared SharedProfile, icon []byte, profilePath, iconPath string) ([]byte, error) {
	t.Helper()

	document := map[string]any{
		"sharedprofile": shared,
	}
	jsonBody, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}

	buf := &bytes.Buffer{}
	zw := zip.NewWriter(buf)

	profileWriter, err := zw.Create(profilePath)
	if err != nil {
		return nil, err
	}
	if _, err := profileWriter.Write(jsonBody); err != nil {
		return nil, err
	}

	if iconPath != "" && len(icon) > 0 {
		iconWriter, err := zw.Create(iconPath)
		if err != nil {
			return nil, err
		}
		if _, err := iconWriter.Write(icon); err != nil {
			return nil, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
