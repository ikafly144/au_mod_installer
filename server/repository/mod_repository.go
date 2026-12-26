package repository

import (
	"context"
	"errors"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
)

var (
	ErrNotFound     = errors.New("record not found")
	ErrConflict     = errors.New("record conflict")
	ErrInvalidState = errors.New("invalid state")
)

type ModRepository interface {
	CreateMod(details *model.ModDetails) (string, error)
	CreateModAudited(ctx context.Context, details *model.ModDetails, auditEntry *audit.Entry) (string, error)
	CreateModVersion(modID string, details *model.ModVersionDetails) (string, error)
	CreateModVersionWithLatest(modID string, details *model.ModVersionDetails, setLatest bool) (string, error)
	CreateModVersionAudited(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry) (string, error)
	CreateModVersionAuthorized(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (string, error)

	GetModIds(next string, limit int) (ids []string, nextID string, err error)
	ListMods(after string, limit int) (mods []model.ModDetails, nextID string, err error)
	GetModDetails(modID string) (*model.ModDetails, error)
	GetModVersionIds(modID string) ([]string, error)
	GetModVersionsAdmin(modID string) ([]model.ModVersionDetails, error)
	GetModVersionDetails(modID, versionID string) (*model.ModVersionDetails, error)

	UpdateMod(modID string, details *model.ModDetails) error
	UpdateModFields(modID string, updates map[string]any) error
	UpdateModAdmin(ctx context.Context, modID string, updates map[string]any, setLatestVersionRef *string, clearLatest bool, auditEntry *audit.Entry) (*model.ModDetails, error)
	UpdateModVersion(modID, versionID string, details *model.ModVersionDetails) error
	UpdateModVersionFields(modID, versionID string, updates map[string]any) error
	UpdateModVersionAdmin(ctx context.Context, modID, versionID string, updates map[string]any, setLatest, clearLatest bool, auditEntry *audit.Entry) (*model.ModVersionDetails, error)
	YankModVersion(modID, versionID string, now time.Time) (*model.ModVersionDetails, error)
	YankModVersionAudited(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry) (*model.ModVersionDetails, error)
	YankModVersionAuthorized(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (*model.ModVersionDetails, error)

	DeleteMod(modID string) error
	DeleteModAudited(ctx context.Context, modID string, auditEntry *audit.Entry) error
	DeleteModVersion(modID, versionID string) error
	DeleteModVersionAudited(ctx context.Context, modID, versionID string, auditEntry *audit.Entry) error
}
