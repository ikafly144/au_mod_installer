package profile

import (
	"archive/zip"
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"maps"
	"strings"

	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

const (
	SharedArchiveProfilePath = "mod-of-us.profile.json"
	SharedArchiveIconPath    = "icon.png"

	maxSharedArchiveProfileSize = 1 << 20 // 1 MiB
	maxSharedArchiveIconSize    = 8 << 20 // 8 MiB
)

type sharedArchiveProfileDocument struct {
	SchemaVersion int            `json:"schema_version,omitempty"`
	Profile       jsontext.Value `json:"profile,omitempty"`
	SharedProfile jsontext.Value `json:"sharedprofile,omitempty"` // legacy v1
}

func EncodeSharedArchive(shared SharedProfile, iconPNG []byte) ([]byte, error) {
	normalized := shared
	normalized.SchemaVersion = SharedProfileSchemaV2
	normalized.Features = NormalizeFeatures(shared.Features)
	if _, hasLegacy := shared.ModVersions[modmgr.ModIDLobbyUtils]; hasLegacy {
		normalized.ModVersions = maps.Clone(shared.ModVersions)
		delete(normalized.ModVersions, modmgr.ModIDLobbyUtils)
	}
	sharedJSON, err := json.Marshal(normalized)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal shared profile: %w", err)
	}
	documentJSON, err := json.Marshal(sharedArchiveProfileDocument{
		SchemaVersion: SharedProfileSchemaV2,
		Profile:       sharedJSON,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to marshal archive profile document: %w", err)
	}

	var buf bytes.Buffer
	archiveWriter := zip.NewWriter(&buf)

	profileWriter, err := archiveWriter.Create(SharedArchiveProfilePath)
	if err != nil {
		return nil, fmt.Errorf("failed to create %s in archive: %w", SharedArchiveProfilePath, err)
	}
	if _, err := profileWriter.Write(documentJSON); err != nil {
		return nil, fmt.Errorf("failed to write %s in archive: %w", SharedArchiveProfilePath, err)
	}

	if len(iconPNG) > 0 {
		iconWriter, err := archiveWriter.Create(SharedArchiveIconPath)
		if err != nil {
			return nil, fmt.Errorf("failed to create %s in archive: %w", SharedArchiveIconPath, err)
		}
		if _, err := iconWriter.Write(iconPNG); err != nil {
			return nil, fmt.Errorf("failed to write %s in archive: %w", SharedArchiveIconPath, err)
		}
	}

	if err := archiveWriter.Close(); err != nil {
		return nil, fmt.Errorf("failed to finalize archive: %w", err)
	}

	return buf.Bytes(), nil
}

func DecodeSharedArchive(reader io.ReaderAt, size int64) (*SharedProfile, []byte, error) {
	if reader == nil {
		return nil, nil, fmt.Errorf("archive reader is nil")
	}

	archiveReader, err := zip.NewReader(reader, size)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open profile archive: %w", err)
	}

	var profileJSON []byte
	var iconPNG []byte
	for _, f := range archiveReader.File {
		switch normalizeArchivePath(f.Name) {
		case SharedArchiveProfilePath:
			profileJSON, err = readZipEntryLimited(f, maxSharedArchiveProfileSize)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to read %s: %w", SharedArchiveProfilePath, err)
			}
		case SharedArchiveIconPath:
			iconPNG, err = readZipEntryLimited(f, maxSharedArchiveIconSize)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to read %s: %w", SharedArchiveIconPath, err)
			}
		}
	}

	if len(profileJSON) == 0 {
		return nil, nil, fmt.Errorf("%s is missing in archive", SharedArchiveProfilePath)
	}

	var document sharedArchiveProfileDocument
	if err := json.Unmarshal(profileJSON, &document); err != nil {
		return nil, nil, fmt.Errorf("failed to parse %s: %w", SharedArchiveProfilePath, err)
	}

	var shared *SharedProfile
	switch document.SchemaVersion {
	case SharedProfileSchemaV2:
		if len(document.Profile) == 0 {
			return nil, nil, fmt.Errorf("profile is missing in %s", SharedArchiveProfilePath)
		}
		shared, err = DecodeSharedProfileV2(document.Profile)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to parse profile in %s: %w", SharedArchiveProfilePath, err)
		}
	case 0, SharedProfileSchemaV1:
		payload := document.SharedProfile
		if len(payload) == 0 && document.SchemaVersion == SharedProfileSchemaV1 {
			payload = document.Profile
		}
		if len(payload) == 0 {
			return nil, nil, fmt.Errorf("sharedprofile is missing in %s", SharedArchiveProfilePath)
		}
		shared, err = DecodeSharedProfileV1(payload)
		if err != nil {
			return nil, nil, fmt.Errorf("failed to parse sharedprofile in %s: %w", SharedArchiveProfilePath, err)
		}
	default:
		return nil, nil, fmt.Errorf("unsupported shared profile schema version: %d", document.SchemaVersion)
	}

	return shared, iconPNG, nil
}

func normalizeArchivePath(name string) string {
	path := strings.ReplaceAll(name, "\\", "/")
	path = strings.TrimPrefix(path, "./")
	path = strings.TrimPrefix(path, "/")
	return path
}

func readZipEntryLimited(file *zip.File, maxBytes int64) ([]byte, error) {
	if file == nil {
		return nil, fmt.Errorf("zip entry is nil")
	}
	if file.UncompressedSize64 > uint64(maxBytes) {
		return nil, fmt.Errorf("entry too large")
	}

	reader, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	data, err := io.ReadAll(io.LimitReader(reader, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("entry too large")
	}
	return data, nil
}
