package updater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"golang.org/x/mod/semver"

	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
	"github.com/ikafly144/au_mod_installer/v2/client/rest"
	restcommon "github.com/ikafly144/au_mod_installer/v2/common/rest"
	"github.com/ikafly144/au_mod_installer/v2/common/versioning"
)

const LatestReleasePageURL = "https://github.com/ikafly144/au_mod_installer/releases/latest"

// ErrNoNewerVersionAvailable indicates the server has no newer release tag than the current version.
var ErrNoNewerVersionAvailable = errors.New("no newer version available")

// Progress reports download progress during an application update.
type Progress struct {
	Downloaded int64
	Total      int64
	Ratio      float64
}

// Service manages update checks, tag resolution, and applying updates without UI dependencies.
type Service struct {
	rest           rest.Client
	prefs          ports.PreferencesStore
	currentVersion string
	isBusy         func() bool
}

// New constructs a new updater Service.
func New(restClient rest.Client, prefs ports.PreferencesStore, currentVersion string, isBusy func() bool) *Service {
	if prefs == nil {
		prefs = ports.NopPreferencesStore{}
	}
	return &Service{
		rest:           restClient,
		prefs:          prefs,
		currentVersion: currentVersion,
		isBusy:         isBusy,
	}
}

// FindBranchVersion resolves the release tag for branch from VersionInfo.
func FindBranchVersion(info *restcommon.VersionInfo, branch string) string {
	return versioning.FindBranchVersion(info, branch)
}

func (s *Service) updateBranch() versioning.Branch {
	branchName := "stable"
	if s != nil && s.prefs != nil {
		branchName = s.prefs.StringWithFallback("core.update_branch", "stable")
	}
	return versioning.BranchFromString(branchName)
}

// CheckAvailable queries the server for an available update for the configured branch and current version.
func (s *Service) CheckAvailable() (tag string, isMandatory bool, err error) {
	if s == nil || s.rest == nil {
		return "", false, errors.New("cannot check for updates in offline mode")
	}
	branch := s.updateBranch()
	info, err := s.rest.GetVersionInfo()
	if err != nil {
		return "", false, err
	}

	branchTag := FindBranchVersion(info, branch.String())
	stableTag := FindBranchVersion(info, versioning.BranchStable.String())
	if branchTag != "" && semver.Compare(branchTag, s.currentVersion) > 0 {
		tag = branchTag
		isMandatory = s.currentVersion != "(devel)" &&
			semver.Prerelease(tag) == "" &&
			semver.Build(tag) == "" &&
			stableTag != "" &&
			semver.Compare(stableTag, s.currentVersion) > 0
	}
	return tag, isMandatory, nil
}

// ResolveLatestTag refreshes the target release tag from the server when a newer one is available.
func (s *Service) ResolveLatestTag(tag string) string {
	latestTag, _, err := s.CheckAvailable()
	if err != nil {
		slog.Warn("Failed to fetch latest version info before update download; using previous tag", "error", err, "tag", tag)
		return tag
	}
	if latestTag != "" && (tag == "" || semver.Compare(latestTag, tag) > 0) {
		slog.Info("Newer version available at download time, upgrading target tag", "original", tag, "latest", latestTag)
		return latestTag
	}
	return tag
}

// ResolveDeprecatedClientTag resolves a strictly newer update tag when the server reports HTTP 410 deprecated.
func (s *Service) ResolveDeprecatedClientTag() (string, error) {
	if s == nil || s.rest == nil {
		return "", errors.New("server client is unavailable")
	}
	branch := s.updateBranch()
	info, err := s.rest.GetVersionInfo()
	if err != nil {
		return "", err
	}

	currentVersion := s.currentVersion
	compareCurrent := currentVersion != "" && currentVersion != "(devel)" && semver.IsValid(currentVersion)
	isAcceptable := func(tag string) bool {
		if tag == "" || !semver.IsValid(tag) {
			return false
		}
		if !compareCurrent {
			return true
		}
		return semver.Compare(tag, currentVersion) > 0
	}

	branchTag := FindBranchVersion(info, branch.String())
	if isAcceptable(branchTag) {
		return branchTag, nil
	}
	stableTag := FindBranchVersion(info, versioning.BranchStable.String())
	if isAcceptable(stableTag) {
		return stableTag, nil
	}
	if compareCurrent && (semver.IsValid(branchTag) || semver.IsValid(stableTag)) {
		return "", ErrNoNewerVersionAvailable
	}
	return "", errors.New("no release tag available for update")
}

// Apply resolves the latest tag and downloads/applies the update.
func (s *Service) Apply(ctx context.Context, tag string, onProgress func(Progress)) (bool, error) {
	targetTag := s.ResolveLatestTag(tag)
	return ApplyTag(ctx, targetTag, onProgress)
}

// ApplyTag downloads and applies the specified release tag.
func ApplyTag(ctx context.Context, tag string, onProgress func(Progress)) (bool, error) {
	return versioning.UpdateWithProgress(ctx, tag, func(downloaded, total int64) {
		if total <= 0 || onProgress == nil {
			return
		}
		ratio := min(float64(downloaded)/float64(total), 1.0)
		onProgress(Progress{
			Downloaded: downloaded,
			Total:      total,
			Ratio:      ratio,
		})
	})
}

// StartPeriodicCheck checks for updates after 3 seconds (unless skipInitial is true) and then hourly.
func (s *Service) StartPeriodicCheck(ctx context.Context, skipInitial bool, onAvailable func(tag string, isMandatory bool)) {
	go func() {
		checkOnce := func() {
			tag, isMandatory, err := s.CheckAvailable()
			if err != nil {
				slog.Error("Failed to check for updates via server", "error", err)
				return
			}
			if tag != "" {
				slog.Info("Update available", "version", tag, "current", s.currentVersion)
				if onAvailable != nil {
					onAvailable(tag, isMandatory)
				}
			} else {
				slog.Info("No updates available", "current", s.currentVersion)
			}
		}

		if !skipInitial {
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
				checkOnce()
			}
		}

		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.isBusy != nil && s.isBusy() {
					continue
				}
				checkOnce()
			}
		}
	}()
}

// FormatBytes formats a byte count into a human-readable string using binary units.
func FormatBytes(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
