package catalog

import (
	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

// Service provides read access to the Mod catalog.
// Admin write operations and external URL verification will be added in PR 1-D.
type Service struct {
	repo repository.ModRepository
}

// NewService constructs a catalog Service backed by repo.
func NewService(repo repository.ModRepository) *Service {
	return &Service{repo: repo}
}

func (s *Service) GetModIds(after string, limit int) ([]string, string, error) {
	switch {
	case limit <= 0:
		limit = 20
	case limit > 100:
		limit = 100
	}
	return s.repo.GetModIds(after, limit)
}

func (s *Service) GetModDetails(modID string) (*model.ModDetails, error) {
	return s.repo.GetModDetails(modID)
}

func (s *Service) GetModVersionIds(modID string) ([]string, error) {
	return s.repo.GetModVersionIds(modID)
}

func (s *Service) GetModVersionDetails(modID, versionID string) (*model.ModVersionDetails, error) {
	return s.repo.GetModVersionDetails(modID, versionID)
}
