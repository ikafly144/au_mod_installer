package rest

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"

	"github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/rest/model"
	"github.com/ikafly144/au_mod_installer/v2/pkg/modmgr"
)

func (c *clientImpl) GetModIDs(limit int, after string, before string) ([]string, error) {
	var mods model.ModListResult

	values := make(url.Values)
	if limit > 0 {
		values.Set("limit", fmt.Sprint(limit))
	}
	if after != "" {
		values.Set("after", after)
	}
	if before != "" {
		values.Set("before", before)
	}

	err := c.do(rest.EndpointGetModList.Compile(values, nil), nil, &mods, 1)
	return mods.IDs, err
}

func (c *clientImpl) GetMod(modID string) (*modmgr.Mod, error) {
	var mod model.ModDetails
	err := c.do(rest.EndpointGetModDetail.Compile(nil, modID), nil, &mod, 1)
	return &modmgr.Mod{ModDetails: mod}, err
}

func (c *clientImpl) GetModVersionIDs(modID string, limit int, after string) ([]string, error) {
	var versions model.ModVersionListResult
	err := c.do(rest.EndpointGetModVersionList.Compile(nil, modID), nil, &versions, 1)
	return versions.IDs, err
}

func (c *clientImpl) GetModVersion(modID string, versionID string) (*modmgr.ModVersion, error) {
	var modVersion modmgr.ModVersion
	err := c.do(rest.EndpointGetModVersionDetail.Compile(nil, modID, versionID), nil, &modVersion, 1)
	return &modVersion, err
}

func (c *clientImpl) GetModThumbnail(modID string) ([]byte, error) {
	var thumbnail []byte
	err := c.do(rest.EndpointGetModThumbnail.Compile(nil, modID), nil, &thumbnail, 1)
	return thumbnail, err
}

func (c *clientImpl) GetLatestModVersion(modID string) (*modmgr.ModVersion, error) {
	mod, err := c.GetMod(modID)
	if err != nil {
		return nil, err
	}
	if mod.LatestVersionID == "" {
		return nil, fmt.Errorf("mod %s does not have a latest version", modID)
	}
	return c.GetModVersion(modID, mod.LatestVersionID)
}

func (c *clientImpl) CheckForUpdates(installedVersions map[string]string) (map[string]*modmgr.ModVersion, error) {
	updates := make(map[string]*modmgr.ModVersion)
	for modID, currentVersion := range installedVersions {
		latest, err := c.GetLatestModVersion(modID)
		if err != nil {
			return nil, fmt.Errorf("failed to check for updates for mod %s: %w", modID, err)
		}
		if latest != nil && latest.VersionID != currentVersion {
			updates[modID] = latest
		}
	}
	return updates, nil
}

func validateSecureBaseURL(rawBaseURL string, insecureErr error) error {
	u, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || u.Host == "" {
		return insecureErr
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := strings.ToLower(u.Hostname())
		if host == "localhost" {
			return nil
		}
		if addr, err := netip.ParseAddr(host); err == nil && addr.IsLoopback() {
			return nil
		}
		return insecureErr
	default:
		return insecureErr
	}
}

func validateAuthBaseURL(rawBaseURL string) error {
	return validateSecureBaseURL(rawBaseURL, ErrAuthInsecureTransport)
}
