package gorm

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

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

func (r *GormRepository) Migrate() error {
	if err := r.db.AutoMigrate(&model.ModDetails{}, &model.ModVersionFile{}, &model.ModVersionDetails{}); err != nil {
		return err
	}
	return nil
}

func (r *GormRepository) CreateMod(details *model.ModDetails) (string, error) {
	if details.Status == "" {
		details.Status = model.StatusPublished
	}
	result := r.db.Create(details)
	if result.Error != nil {
		return "", mapGormError(result.Error)
	}
	return details.ID, nil
}

func (r *GormRepository) GetModIds(after string, limit int) ([]string, string, error) {
	var ids []string
	var next string

	query := r.db.Model(&model.ModDetails{}).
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
	return r.CreateModVersionWithLatest(modID, details, false)
}

func (r *GormRepository) CreateModVersionWithLatest(modID string, details *model.ModVersionDetails, setLatest bool) (string, error) {
	err := r.db.Transaction(func(tx *gorm.DB) error {
		var existingMod model.ModDetails
		if err := tx.Select("id").First(&existingMod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
		var dupCount int64
		if err := tx.Model(&model.ModVersionDetails{}).Where("mod_id = ? AND version_id = ?", modID, details.VersionID).Count(&dupCount).Error; err != nil {
			return mapGormError(err)
		}
		if dupCount > 0 {
			return repository.ErrConflict
		}
		details.ModID = modID
		if details.Status == "" {
			details.Status = model.StatusPublished
		}
		if err := tx.Create(details).Error; err != nil {
			return mapGormError(err)
		}
		if setLatest {
			if err := tx.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", details.ID).Error; err != nil {
				return mapGormError(err)
			}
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

func (r *GormRepository) YankModVersion(modID, versionID string, now time.Time) (*model.ModVersionDetails, error) {
	var yanked model.ModVersionDetails
	err := r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Preload("Files").First(&yanked, "mod_id = ? AND (version_id = ? OR id = ?)", modID, versionID, versionID).Error; err != nil {
			return mapGormError(err)
		}
		if err := tx.Model(&model.ModVersionDetails{}).
			Where("id = ?", yanked.ID).
			Updates(map[string]any{
				"status":    model.StatusYanked,
				"yanked_at": now,
			}).Error; err != nil {
			return mapGormError(err)
		}
		yanked.Status = model.StatusYanked
		t := now
		yanked.YankedAt = &t

		var mod model.ModDetails
		if err := tx.Select("id", "latest_version_id").First(&mod, "id = ?", modID).Error; err != nil {
			return mapGormError(err)
		}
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
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &yanked, nil
}

func (r *GormRepository) DeleteMod(modID string) error {
	mod, err := r.GetModDetails(modID)
	if err != nil {
		return err
	}
	result := r.db.Select("Versions", "Files").Delete(&mod)
	return mapGormError(result.Error)
}

func (r *GormRepository) DeleteModVersion(modID, versionID string) error {
	version, err := r.GetModVersionDetails(modID, versionID)
	if err != nil {
		return err
	}

	var mod model.ModDetails
	if err := r.db.First(&mod, "id = ?", modID).Error; err == nil {
		if mod.LatestVersionID != nil && *mod.LatestVersionID == version.ID {
			var remainingLatest model.ModVersionDetails
			if err := r.db.Where("mod_id = ? AND id != ? AND status != ?", modID, version.ID, model.StatusYanked).Order("created_at DESC").First(&remainingLatest).Error; err == nil {
				_ = r.db.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", remainingLatest.ID).Error
			} else {
				_ = r.db.Model(&model.ModDetails{}).Where("id = ?", modID).Update("latest_version_id", nil).Error
			}
		}
	}

	result := r.db.Select("Files").Delete(&version)
	return mapGormError(result.Error)
}
