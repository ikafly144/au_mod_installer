package main

import (
	"fmt"
	"strings"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	DefaultAPISchemasSpec = "v1,v2,v3"
)

type APISchemaTarget string

const (
	APISchemaTargetV1         APISchemaTarget = rest.APIVersionV1
	APISchemaTargetV2         APISchemaTarget = rest.APIVersionV2
	APISchemaTargetV3         APISchemaTarget = rest.APIVersionV3
	APISchemaTargetLatest     APISchemaTarget = "latest"
	APISchemaTargetDeprecated APISchemaTarget = "deprecated"
)

type APISchemaMount struct {
	MountPath string
	Target    APISchemaTarget
}

func (m APISchemaMount) ResolvedVersion() string {
	switch m.Target {
	case APISchemaTargetV1:
		return rest.APIVersionV1
	case APISchemaTargetV2:
		return rest.APIVersionV2
	case APISchemaTargetV3:
		return rest.APIVersionV3
	case APISchemaTargetLatest:
		return rest.APIVersionLatest
	default:
		return ""
	}
}

type RouterConfig struct {
	PathPrefix     string
	Mounts         []APISchemaMount
	TrustedProxies []string
}

func isValidMountSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, "health") {
		return false
	}
	for _, r := range seg {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum && r != '.' && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func isValidSchemaTarget(target APISchemaTarget) bool {
	switch target {
	case APISchemaTargetV1, APISchemaTargetV2, APISchemaTargetV3, APISchemaTargetLatest, APISchemaTargetDeprecated:
		return true
	default:
		return false
	}
}

func ParseAPISchemas(spec string) ([]APISchemaMount, error) {
	if strings.TrimSpace(spec) == "" {
		return nil, fmt.Errorf("API_SCHEMAS must specify at least one schema mount")
	}
	parts := strings.Split(spec, ",")
	mounts := make([]APISchemaMount, 0, len(parts))
	seen := make(map[string]bool, len(parts))

	for _, raw := range parts {
		entry := strings.TrimSpace(raw)
		if entry == "" {
			return nil, fmt.Errorf("invalid API_SCHEMAS entry: empty item in %q", spec)
		}
		var mountPath string
		var target APISchemaTarget
		if !strings.Contains(entry, ":") {
			name := strings.ToLower(strings.Trim(entry, "/"))
			switch name {
			case rest.APIVersionV1:
				mountPath = rest.APIVersionV1
				target = APISchemaTargetV1
			case rest.APIVersionV2:
				mountPath = rest.APIVersionV2
				target = APISchemaTargetV2
			case rest.APIVersionV3:
				mountPath = rest.APIVersionV3
				target = APISchemaTargetV3
			case "latest":
				mountPath = "latest"
				target = APISchemaTargetLatest
			default:
				return nil, fmt.Errorf("invalid API_SCHEMAS entry %q: unknown schema (use <mount>:<target> for aliases)", entry)
			}
		} else {
			rawMount, rawTarget, _ := strings.Cut(entry, ":")
			if strings.Contains(rawTarget, ":") {
				return nil, fmt.Errorf("invalid API_SCHEMAS entry %q: expected <mount>:<target>", entry)
			}
			mountPath = strings.Trim(strings.TrimSpace(rawMount), "/")
			if !isValidMountSegment(mountPath) {
				return nil, fmt.Errorf("invalid API_SCHEMAS mount path %q", rawMount)
			}
			target = APISchemaTarget(strings.ToLower(strings.TrimSpace(rawTarget)))
			if !isValidSchemaTarget(target) {
				return nil, fmt.Errorf("invalid API_SCHEMAS target %q for mount %q", rawTarget, mountPath)
			}
		}
		lowerMount := strings.ToLower(mountPath)
		if seen[lowerMount] {
			return nil, fmt.Errorf("duplicate API_SCHEMAS mount path %q", mountPath)
		}
		seen[lowerMount] = true
		mounts = append(mounts, APISchemaMount{
			MountPath: mountPath,
			Target:    target,
		})
	}
	if len(mounts) == 0 {
		return nil, fmt.Errorf("API_SCHEMAS must specify at least one schema mount")
	}
	return mounts, nil
}

func (cfg RouterConfig) Validate() error {
	if err := validatePathPrefix(cfg.PathPrefix); err != nil {
		return err
	}
	if len(cfg.Mounts) == 0 {
		return fmt.Errorf("at least one API schema mount is required")
	}
	seen := make(map[string]bool, len(cfg.Mounts))
	for _, m := range cfg.Mounts {
		if !isValidMountSegment(m.MountPath) {
			return fmt.Errorf("invalid API schema mount path %q", m.MountPath)
		}
		if !isValidSchemaTarget(m.Target) {
			return fmt.Errorf("invalid API schema target %q for mount %q", m.Target, m.MountPath)
		}
		lower := strings.ToLower(m.MountPath)
		if seen[lower] {
			return fmt.Errorf("duplicate API schema mount path %q", m.MountPath)
		}
		seen[lower] = true
	}
	return nil
}
