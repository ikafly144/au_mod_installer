package repository

import (
	"errors"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/server/model"
)

var (
	ErrNotFound = errors.New("record not found")
	ErrConflict = errors.New("record conflict")
)

type ModRepository interface {
	CreateMod(details *model.ModDetails) (string, error)
	CreateModVersion(modID string, details *model.ModVersionDetails) (string, error)
	CreateModVersionWithLatest(modID string, details *model.ModVersionDetails, setLatest bool) (string, error)

	GetModIds(next string, limit int) (ids []string, nextID string, err error)
	ListMods(after string, limit int) (mods []model.ModDetails, nextID string, err error)
	GetModDetails(modID string) (*model.ModDetails, error)
	GetModVersionIds(modID string) ([]string, error)
	GetModVersionsAdmin(modID string) ([]model.ModVersionDetails, error)
	GetModVersionDetails(modID, versionID string) (*model.ModVersionDetails, error)

	UpdateMod(modID string, details *model.ModDetails) error
	UpdateModFields(modID string, updates map[string]any) error
	UpdateModVersion(modID, versionID string, details *model.ModVersionDetails) error
	UpdateModVersionFields(modID, versionID string, updates map[string]any) error
	YankModVersion(modID, versionID string, now time.Time) (*model.ModVersionDetails, error)

	DeleteMod(modID string) error
	DeleteModVersion(modID, versionID string) error
}
