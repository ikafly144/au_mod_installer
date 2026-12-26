package catalog

import (
	"context"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

// Service provides read and admin write access to the Mod catalog.
type Service struct {
	repo repository.ModRepository
}

// NewService constructs a catalog Service backed by repo.
func NewService(repo repository.ModRepository) *Service {
	return &Service{repo: repo}
}

func clampModLimit(limit int) int {
	switch {
	case limit <= 0:
		return 20
	case limit > 100:
		return 100
	default:
		return limit
	}
}

func (s *Service) GetModIds(after string, limit int) ([]string, string, error) {
	return s.repo.GetModIds(after, clampModLimit(limit))
}

func (s *Service) ListMods(after string, limit int) ([]model.ModDetails, string, error) {
	return s.repo.ListMods(after, clampModLimit(limit))
}

func (s *Service) GetModDetails(modID string) (*model.ModDetails, error) {
	return s.repo.GetModDetails(modID)
}

func (s *Service) GetModVersionIds(modID string) ([]string, error) {
	return s.repo.GetModVersionIds(modID)
}

func (s *Service) GetModVersionsAdmin(modID string) ([]model.ModVersionDetails, error) {
	return s.repo.GetModVersionsAdmin(modID)
}

func (s *Service) GetModVersionDetails(modID, versionID string) (*model.ModVersionDetails, error) {
	return s.repo.GetModVersionDetails(modID, versionID)
}

func (s *Service) CreateMod(details *model.ModDetails) (string, error) {
	return s.repo.CreateMod(details)
}

func (s *Service) CreateModAudited(ctx context.Context, details *model.ModDetails, auditEntry *audit.Entry) (string, error) {
	return s.repo.CreateModAudited(ctx, details, auditEntry)
}

func (s *Service) UpdateModFields(modID string, updates map[string]any) error {
	return s.repo.UpdateModFields(modID, updates)
}

func (s *Service) UpdateModAdmin(ctx context.Context, modID string, updates map[string]any, setLatestVersionRef *string, clearLatest bool, auditEntry *audit.Entry) (*model.ModDetails, error) {
	return s.repo.UpdateModAdmin(ctx, modID, updates, setLatestVersionRef, clearLatest, auditEntry)
}

func (s *Service) DeleteMod(modID string) error {
	return s.repo.DeleteMod(modID)
}

func (s *Service) DeleteModAudited(ctx context.Context, modID string, auditEntry *audit.Entry) error {
	return s.repo.DeleteModAudited(ctx, modID, auditEntry)
}

func (s *Service) CreateModVersionWithLatest(modID string, details *model.ModVersionDetails, setLatest bool) (string, error) {
	return s.repo.CreateModVersionWithLatest(modID, details, setLatest)
}

func (s *Service) CreateModVersionAudited(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry) (string, error) {
	return s.repo.CreateModVersionAudited(ctx, modID, details, setLatest, auditEntry)
}

func (s *Service) CreateModVersionAuthorized(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (string, error) {
	return s.repo.CreateModVersionAuthorized(ctx, modID, details, setLatest, auditEntry, authorizeFn)
}

func (s *Service) UpdateModVersionFields(modID, versionID string, updates map[string]any) error {
	return s.repo.UpdateModVersionFields(modID, versionID, updates)
}

func (s *Service) UpdateModVersionAdmin(ctx context.Context, modID, versionID string, updates map[string]any, setLatest, clearLatest bool, auditEntry *audit.Entry) (*model.ModVersionDetails, error) {
	return s.repo.UpdateModVersionAdmin(ctx, modID, versionID, updates, setLatest, clearLatest, auditEntry)
}

func (s *Service) YankModVersion(modID, versionID string, now time.Time) (*model.ModVersionDetails, error) {
	return s.repo.YankModVersion(modID, versionID, now)
}

func (s *Service) YankModVersionAudited(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry) (*model.ModVersionDetails, error) {
	return s.repo.YankModVersionAudited(ctx, modID, versionID, now, auditEntry)
}

func (s *Service) YankModVersionAuthorized(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (*model.ModVersionDetails, error) {
	return s.repo.YankModVersionAuthorized(ctx, modID, versionID, now, auditEntry, authorizeFn)
}

func (s *Service) DeleteModVersion(modID, versionID string) error {
	return s.repo.DeleteModVersion(modID, versionID)
}

func (s *Service) DeleteModVersionAudited(ctx context.Context, modID, versionID string, auditEntry *audit.Entry) error {
	return s.repo.DeleteModVersionAudited(ctx, modID, versionID, auditEntry)
}
