package gorm

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

type GormRepository struct {
	db *gorm.DB
}

func NewGormRepository(db *gorm.DB) *GormRepository {
	return &GormRepository{db: db}
}

func mapGormError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return repository.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return repository.ErrConflict
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return repository.ErrConflict
	}
	return err
}

func insertAuditTx(tx *gorm.DB, entry *audit.Entry) error {
	if entry == nil {
		return nil
	}
	norm, diffBytes, err := audit.NormalizeEntry(*entry)
	if err != nil {
		return err
	}
	return tx.Exec(`
		INSERT INTO audit_logs (id, actor_account_id, actor_type, action, target_type, target_id, diff_json, ip_hash, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, norm.ID, norm.ActorAccountID, norm.ActorType, norm.Action, norm.TargetType, norm.TargetID, diffBytes, norm.IPHash, norm.CreatedAt).Error
}

func (r *GormRepository) Migrate() error {
	if err := r.db.AutoMigrate(&model.ModDetails{}, &model.ModVersionFile{}, &model.ModVersionDetails{}); err != nil {
		return err
	}
	return nil
}

func (r *GormRepository) CreateMod(details *model.ModDetails) (string, error) {
	return r.CreateModAudited(context.Background(), details, nil)
}

func (r *GormRepository) CreateModAudited(ctx context.Context, details *model.ModDetails, auditEntry *audit.Entry) (string, error) {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if details.Status == "" {
			details.Status = model.StatusPublished
		}
		if err := tx.Create(details).Error; err != nil {
			return mapGormError(err)
		}
		if auditEntry != nil {
			entry := *auditEntry
			if entry.TargetID == "" {
				entry.TargetID = details.ID
			}
			if err := insertAuditTx(tx, &entry); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return details.ID, nil
}

func (r *GormRepository) GetModIds(after string, limit int) ([]string, string, error) {
	var ids []string
	var next string

	query := r.db.Model(&model.ModDetails{}).
		Where("status = ? OR status = ''", model.StatusPublished).
		Order("created_at DESC").
		Order("id DESC")

	if after != "" {
		var cursor model.ModDetails
		if err := r.db.Select("id", "created_at").First(&cursor, "id = ?", after).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return []string{}, "", nil
			}
			return nil, "", mapGormError(err)
		}
		query = query.Where(
			"created_at < ? OR (created_at = ? AND id < ?)",
			cursor.CreatedAt,
			cursor.CreatedAt,
			cursor.ID,
		)
	}

	result := query.Limit(limit).Pluck("id", &ids)
	if result.Error != nil {
		return nil, "", mapGormError(result.Error)
	}

	if len(ids) > 0 {
		next = ids[len(ids)-1]
	}

	return ids, next, nil
}

func (r *GormRepository) ListMods(after string, limit int) ([]model.ModDetails, string, error) {
	var mods []model.ModDetails
	var next string

	query := r.db.Model(&model.ModDetails{}).
		Order("created_at DESC").
		Order("id DESC")

	if after != "" {
		var cursor model.ModDetails
		if err := r.db.Select("id", "created_at").First(&cursor, "id = ?", after).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return []model.ModDetails{}, "", nil
			}
			return nil, "", mapGormError(err)
		}
		query = query.Where(
			"created_at < ? OR (created_at = ? AND id < ?)",
			cursor.CreatedAt,
			cursor.CreatedAt,
			cursor.ID,
		)
	}

	if err := query.Limit(limit).Find(&mods).Error; err != nil {
		return nil, "", mapGormError(err)
	}
	for i := range mods {
		if mods[i].LatestVersionID != nil {
			var latestVersion model.ModVersionDetails
			if err := r.db.Select("version_id").First(&latestVersion, "id = ?", *mods[i].LatestVersionID).Error; err == nil {
				mods[i].LatestVersionExternal = latestVersion.VersionID
			}
		}
	}
	if len(mods) > 0 {
		next = mods[len(mods)-1].ID
	}
	return mods, next, nil
}

func (r *GormRepository) GetModDetails(modID string) (*model.ModDetails, error) {
	var mod model.ModDetails
	result := r.db.First(&mod, "id = ?", modID)
	if result.Error != nil {
		return nil, mapGormError(result.Error)
	}
	if mod.LatestVersionID != nil {
		var latestVersion model.ModVersionDetails
		if err := r.db.Select("version_id").First(&latestVersion, "id = ?", *mod.LatestVersionID).Error; err == nil {
			mod.LatestVersionExternal = latestVersion.VersionID
		}
	}
	return &mod, nil
}

func (r *GormRepository) CreateModVersion(modID string, details *model.ModVersionDetails) (string, error) {
	return r.CreateModVersionAudited(context.Background(), modID, details, false, nil)
}

func (r *GormRepository) CreateModVersionWithLatest(modID string, details *model.ModVersionDetails, setLatest bool) (string, error) {
	return r.CreateModVersionAudited(context.Background(), modID, details, setLatest, nil)
}

func (r *GormRepository) CreateModVersionAudited(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry) (string, error) {
	return r.CreateModVersionAuthorized(ctx, modID, details, setLatest, auditEntry, nil)
}

func (r *GormRepository) CreateModVersionAuthorized(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (string, error) {
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existingMod model.ModDetails
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&existingMod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		if authorizeFn != nil {
			if err := authorizeFn(&existingMod); err != nil {
				return err
			}
		}
		details.ModID = modID
		if details.Status == "" {
			details.Status = model.StatusPublished
		}
		// Relies on uidx_mod_version_details_mod_version unique index for race-free duplicate detection.
		if err := tx.Create(details).Error; err != nil {
			return mapGormError(err)
		}
		if setLatest {
			if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", details.ID).Error; err != nil {
				return mapGormError(err)
			}
		}
		if err := insertAuditTx(tx, auditEntry); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return details.VersionID, nil
}

func (r *GormRepository) GetModVersionIds(modID string) ([]string, error) {
	var ids []string
	result := r.db.Model(&model.ModVersionDetails{}).
		Where("mod_id = ? AND status != ?", modID, model.StatusYanked).
		Order("created_at ASC").
		Pluck("version_id", &ids)
	if result.Error != nil {
		return nil, mapGormError(result.Error)
	}
	return ids, nil
}

func (r *GormRepository) GetModVersionsAdmin(modID string) ([]model.ModVersionDetails, error) {
	var mod model.ModDetails
	if err := r.db.Select("id").First(&mod, "id = ?", modID).Error; err != nil {
		return nil, mapGormError(err)
	}
	var versions []model.ModVersionDetails
	if err := r.db.Preload("Files").Where("mod_id = ?", modID).Order("created_at ASC").Find(&versions).Error; err != nil {
		return nil, mapGormError(err)
	}
	return versions, nil
}

func (r *GormRepository) GetModVersionDetails(modID, versionID string) (*model.ModVersionDetails, error) {
	var version model.ModVersionDetails
	result := r.db.Preload("Files").First(&version, "mod_id = ? AND (version_id = ? OR id = ?)", modID, versionID, versionID)
	if result.Error != nil {
		return nil, mapGormError(result.Error)
	}
	return &version, nil
}

func (r *GormRepository) UpdateMod(modID string, details *model.ModDetails) error {
	result := r.db.Model(&model.ModDetails{}).Where("id = ?", modID).Updates(details)
	if result.Error != nil {
		return mapGormError(result.Error)
	}
	if result.RowsAffected == 0 {
		return repository.ErrNotFound
	}
	return nil
}

func (r *GormRepository) UpdateModFields(modID string, updates map[string]any) error {
	result := r.db.Model(&model.ModDetails{}).Where("id = ?", modID).Updates(updates)
	if result.Error != nil {
		return mapGormError(result.Error)
	}
	if result.RowsAffected == 0 {
		return repository.ErrNotFound
	}
	return nil
}

func (r *GormRepository) UpdateModAdmin(ctx context.Context, modID string, updates map[string]any, setLatestVersionRef *string, clearLatest bool, auditEntry *audit.Entry) (*model.ModDetails, error) {
	var mod model.ModDetails
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&mod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		fields := make(map[string]any, len(updates)+1)
		for k, v := range updates {
			fields[k] = v
		}
		if clearLatest {
			fields["latest_version_id"] = nil
		} else if setLatestVersionRef != nil {
			var ver model.ModVersionDetails
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				First(&ver, "mod_id = ? AND (version_id = ? OR id = ?)", modID, *setLatestVersionRef, *setLatestVersionRef).Error; err != nil {
				return mapGormError(err)
			}
			if ver.Status == model.StatusYanked {
				return repository.ErrInvalidState
			}
			fields["latest_version_id"] = ver.ID
		}
		if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Updates(fields).Error; err != nil {
			return mapGormError(err)
		}
		if err := insertAuditTx(tx, auditEntry); err != nil {
			return err
		}
		if err := tx.First(&mod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		if mod.LatestVersionID != nil {
			var latestVersion model.ModVersionDetails
			if err := tx.Select("version_id").First(&latestVersion, "id = ?", *mod.LatestVersionID).Error; err == nil {
				mod.LatestVersionExternal = latestVersion.VersionID
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &mod, nil
}

func (r *GormRepository) UpdateModVersion(modID, versionID string, details *model.ModVersionDetails) error {
	result := r.db.Model(&model.ModVersionDetails{}).Where("mod_id = ? AND (version_id = ? OR id = ?)", modID, versionID, versionID).Updates(details)
	if result.Error != nil {
		return mapGormError(result.Error)
	}
	if result.RowsAffected == 0 {
		return repository.ErrNotFound
	}
	return nil
}

func (r *GormRepository) UpdateModVersionFields(modID, versionID string, updates map[string]any) error {
	result := r.db.Model(&model.ModVersionDetails{}).Where("mod_id = ? AND (version_id = ? OR id = ?)", modID, versionID, versionID).Updates(updates)
	if result.Error != nil {
		return mapGormError(result.Error)
	}
	if result.RowsAffected == 0 {
		return repository.ErrNotFound
	}
	return nil
}

func (r *GormRepository) UpdateModVersionAdmin(ctx context.Context, modID, versionID string, updates map[string]any, setLatest, clearLatest bool, auditEntry *audit.Entry) (*model.ModVersionDetails, error) {
	var ver model.ModVersionDetails
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var mod model.ModDetails
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "latest_version_id").First(&mod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Preload("Files").
			First(&ver, "mod_id = ? AND (version_id = ? OR id = ?)", modID, versionID, versionID).Error; err != nil {
			return mapGormError(err)
		}
		// Validate setLatest BEFORE mutating any metadata so rejected requests leave no partial changes.
		if setLatest && ver.Status == model.StatusYanked {
			return repository.ErrInvalidState
		}
		if len(updates) > 0 {
			if err := tx.Model(&model.ModVersionDetails{}).Where("id = ?", ver.ID).Updates(updates).Error; err != nil {
				return mapGormError(err)
			}
		}
		if setLatest {
			if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", ver.ID).Error; err != nil {
				return mapGormError(err)
			}
		} else if clearLatest {
			if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", nil).Error; err != nil {
				return mapGormError(err)
			}
		}
		if err := insertAuditTx(tx, auditEntry); err != nil {
			return err
		}
		if err := tx.Preload("Files").First(&ver, "id = ?", ver.ID).Error; err != nil {
			return mapGormError(err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &ver, nil
}

func (r *GormRepository) YankModVersion(modID, versionID string, now time.Time) (*model.ModVersionDetails, error) {
	return r.YankModVersionAudited(context.Background(), modID, versionID, now, nil)
}

func (r *GormRepository) YankModVersionAudited(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry) (*model.ModVersionDetails, error) {
	return r.YankModVersionAuthorized(ctx, modID, versionID, now, auditEntry, nil)
}

func (r *GormRepository) YankModVersionAuthorized(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (*model.ModVersionDetails, error) {
	var yanked model.ModVersionDetails
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock mod_details first to serialize concurrent yanks and set_latest updates for the same mod.
		var mod model.ModDetails
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&mod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		if authorizeFn != nil {
			if err := authorizeFn(&mod); err != nil {
				return err
			}
		}
		lookupErr := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Preload("Files").
			First(&yanked, "mod_id = ? AND version_id = ?", modID, versionID).Error
		if errors.Is(lookupErr, gorm.ErrRecordNotFound) && authorizeFn == nil {
			lookupErr = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Preload("Files").
				First(&yanked, "mod_id = ? AND id = ?", modID, versionID).Error
		}
		if lookupErr != nil {
			return mapGormError(lookupErr)
		}
		if err := tx.Model(&model.ModVersionDetails{}).
			Where("id = ?", yanked.ID).
			Updates(map[string]any{
				"status":     model.StatusYanked,
				"yanked_at":  now,
				"updated_at": now,
			}).Error; err != nil {
			return mapGormError(err)
		}
		yanked.Status = model.StatusYanked
		t := now
		yanked.YankedAt = &t
		yanked.UpdatedAt = now

		if mod.LatestVersionID != nil && *mod.LatestVersionID == yanked.ID {
			var nextLatest model.ModVersionDetails
			err := tx.Where("mod_id = ? AND id != ? AND status != ?", modID, yanked.ID, model.StatusYanked).
				Order("created_at DESC").
				First(&nextLatest).Error
			switch {
			case err == nil:
				if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", nextLatest.ID).Error; err != nil {
					return mapGormError(err)
				}
			case errors.Is(err, gorm.ErrRecordNotFound):
				if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", nil).Error; err != nil {
					return mapGormError(err)
				}
			default:
				return mapGormError(err)
			}
		}
		if err := insertAuditTx(tx, auditEntry); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &yanked, nil
}

func (r *GormRepository) DeleteMod(modID string) error {
	return r.DeleteModAudited(context.Background(), modID, nil)
}

func (r *GormRepository) DeleteModAudited(ctx context.Context, modID string, auditEntry *audit.Entry) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var mod model.ModDetails
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&mod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		if err := tx.Select("Versions", "Files").Delete(&mod).Error; err != nil {
			return mapGormError(err)
		}
		return insertAuditTx(tx, auditEntry)
	})
}

func (r *GormRepository) DeleteModVersion(modID, versionID string) error {
	return r.DeleteModVersionAudited(context.Background(), modID, versionID, nil)
}

func (r *GormRepository) DeleteModVersionAudited(ctx context.Context, modID, versionID string, auditEntry *audit.Entry) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var mod model.ModDetails
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "latest_version_id").First(&mod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		var version model.ModVersionDetails
		if err := tx.Preload("Files").First(&version, "mod_id = ? AND (version_id = ? OR id = ?)", modID, versionID, versionID).Error; err != nil {
			return mapGormError(err)
		}
		if mod.LatestVersionID != nil && *mod.LatestVersionID == version.ID {
			var remainingLatest model.ModVersionDetails
			err := tx.Where("mod_id = ? AND id != ? AND status != ?", modID, version.ID, model.StatusYanked).Order("created_at DESC").First(&remainingLatest).Error
			switch {
			case err == nil:
				if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", remainingLatest.ID).Error; err != nil {
					return mapGormError(err)
				}
			case errors.Is(err, gorm.ErrRecordNotFound):
				if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", nil).Error; err != nil {
					return mapGormError(err)
				}
			default:
				return mapGormError(err)
			}
		}
		if err := tx.Select("Files").Delete(&version).Error; err != nil {
			return mapGormError(err)
		}
		return insertAuditTx(tx, auditEntry)
	})
}
