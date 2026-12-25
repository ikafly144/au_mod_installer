package musmgr

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	restmodel "github.com/ikafly144/au_mod_installer/v2/common/rest/model"
)

func parseFileFlag(val string) *parsedFile {
	pf := &parsedFile{
		Type:           string(restmodel.ContentTypeArchive),
		TargetPlatform: string(restmodel.TargetPlatformAny),
	}

	if strings.HasPrefix(val, "http://") || strings.HasPrefix(val, "https://") {
		if !strings.Contains(val, "type=") && !strings.Contains(val, "url=") && !strings.Contains(val, "sha256=") {
			pf.URLs = append(pf.URLs, val)
			return pf
		}
	}

	if !strings.Contains(val, "=") {
		pf.URLs = append(pf.URLs, val)
		return pf
	}

	for part := range strings.SplitSeq(val, ";") {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) == 2 {
			kStr := strings.TrimSpace(kv[0])
			vStr := strings.TrimSpace(kv[1])
			switch kStr {
			case "filename", "name":
				pf.Filename = vStr
			case "type":
				pf.Type = vStr
			case "url":
				for u := range strings.SplitSeq(vStr, "|") {
					if trimmed := strings.TrimSpace(u); trimmed != "" {
						pf.URLs = append(pf.URLs, trimmed)
					}
				}
			case "extract_path":
				pf.ExtractPath = &vStr
			case "target_platform":
				pf.TargetPlatform = vStr
			case "sha256", "expected_sha256":
				pf.ExpectedSHA256 = vStr
			}
		}
	}

	return pf
}

func parseFeatures(raw []string) map[string]any {
	features := make(map[string]any)
	for _, item := range raw {
		kv := strings.SplitN(item, "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.TrimSpace(kv[0])
		if key == "" {
			continue
		}
		value := strings.ToLower(strings.TrimSpace(kv[1]))
		switch value {
		case "1", "true", "yes", "on":
			features[key] = true
		case "0", "false", "no", "off":
			features[key] = false
		default:
			features[key] = strings.TrimSpace(kv[1])
		}
	}
	return features
}

func nextVersionID(existingIDs []string) string {
	highest := ""
	for _, id := range existingIDs {
		semID := id
		if !strings.HasPrefix(semID, "v") {
			semID = "v" + semID
		}
		if semver.IsValid(semID) {
			if highest == "" || semver.Compare(semID, highest) > 0 {
				highest = semID
			}
		}
	}

	if highest == "" {
		return "1.0.0"
	}

	base, _, _ := strings.Cut(strings.TrimPrefix(highest, "v"), "-")
	base = strings.SplitN(base, "+", 2)[0]
	parts := strings.Split(base, ".")
	var major, minor, patch int
	if len(parts) > 0 {
		major, _ = strconv.Atoi(parts[0])
	}
	if len(parts) > 1 {
		minor, _ = strconv.Atoi(parts[1])
	}
	if len(parts) > 2 {
		patch, _ = strconv.Atoi(parts[2])
	}

	return fmt.Sprintf("%d.%d.%d", major, minor, patch+1)
}

func parseDependencies(rawDeps []string) []restmodel.ModVersionDependency {
	var deps []restmodel.ModVersionDependency
	for _, d := range rawDeps {
		parts := strings.SplitN(d, ":", 3)
		if len(parts) < 2 {
			continue
		}
		depType := restmodel.DependencyTypeRequired
		versionConstraint := parts[1]
		if decoded, err := url.PathUnescape(versionConstraint); err == nil {
			versionConstraint = decoded
		} else if decoded, err := url.QueryUnescape(versionConstraint); err == nil {
			versionConstraint = decoded
		}
		if len(parts) > 2 {
			depType = restmodel.DependencyType(parts[2])
		}
		deps = append(deps, restmodel.ModVersionDependency{
			ModID:          parts[0],
			VersionID:      versionConstraint,
			DependencyType: depType,
		})
	}
	return deps
}
