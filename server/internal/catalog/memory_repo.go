package catalog

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/server/internal/audit"
	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

// MemoryRepository is a thread-safe in-memory repository.ModRepository for unit tests.
type MemoryRepository struct {
	mu         sync.Mutex
	mods       map[string]model.ModDetails
	versions   map[string]map[string]model.ModVersionDetails // modID -> internalID -> version
	auditStore audit.Store
}

// NewMemoryRepository creates an empty in-memory catalog repository.
func NewMemoryRepository() *MemoryRepository {
	return NewMemoryRepositoryWithAudit(nil)
}

// NewMemoryRepositoryWithAudit creates an in-memory catalog repository that atomically records audit entries.
func NewMemoryRepositoryWithAudit(auditStore audit.Store) *MemoryRepository {
	return &MemoryRepository{
		mods:       make(map[string]model.ModDetails),
		versions:   make(map[string]map[string]model.ModVersionDetails),
		auditStore: auditStore,
	}
}

func (m *MemoryRepository) recordAuditLocked(ctx context.Context, entry *audit.Entry) error {
	if m.auditStore == nil || entry == nil {
		return nil
	}
	return m.auditStore.Record(ctx, *entry)
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneTimePtr(p *time.Time) *time.Time {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneMod(m model.ModDetails) model.ModDetails {
	m.ThumbnailURI = cloneStrPtr(m.ThumbnailURI)
	m.SourceRepo = cloneStrPtr(m.SourceRepo)
	m.AllowedOIDCRefPattern = cloneStrPtr(m.AllowedOIDCRefPattern)
	m.ApprovedAt = cloneTimePtr(m.ApprovedAt)
	m.ApprovedByAccountID = cloneStrPtr(m.ApprovedByAccountID)
	m.SuspendedAt = cloneTimePtr(m.SuspendedAt)
	m.SuspendedReason = cloneStrPtr(m.SuspendedReason)
	m.LatestVersionID = cloneStrPtr(m.LatestVersionID)
	m.Versions = nil
	m.Files = nil
	return m
}

func cloneFile(f model.ModVersionFile) model.ModVersionFile {
	f.ModID = cloneStrPtr(f.ModID)
	f.VersionID = cloneStrPtr(f.VersionID)
	f.ExtractPath = cloneStrPtr(f.ExtractPath)
	if f.Hashes != nil {
		h := make(model.StringMap, len(f.Hashes))
		maps.Copy(h, f.Hashes)
		f.Hashes = h
	}
	if f.Downloads != nil {
		f.Downloads = append(model.StringArray(nil), f.Downloads...)
	}
	return f
}

func cloneVersion(v model.ModVersionDetails) model.ModVersionDetails {
	v.YankedAt = cloneTimePtr(v.YankedAt)
	v.PublishedByAccountID = cloneStrPtr(v.PublishedByAccountID)
	if v.Dependencies != nil {
		v.Dependencies = append(model.DependencyArray(nil), v.Dependencies...)
	}
	if v.Features != nil {
		f := make(model.Features, len(v.Features))
		maps.Copy(f, v.Features)
		v.Features = f
	}
	if v.Files != nil {
		files := make([]model.ModVersionFile, len(v.Files))
		for i, item := range v.Files {
			files[i] = cloneFile(item)
		}
		v.Files = files
	}
	return v
}

func (m *MemoryRepository) resolveLatestLocked(mod *model.ModDetails) {
	mod.LatestVersionExternal = ""
	if mod.LatestVersionID == nil {
		return
	}
	if vers, ok := m.versions[mod.ID]; ok {
		if v, exists := vers[*mod.LatestVersionID]; exists {
			mod.LatestVersionExternal = v.VersionID
		}
	}
}

func (m *MemoryRepository) CreateMod(details *model.ModDetails) (string, error) {
	return m.CreateModAudited(context.Background(), details, nil)
}

func (m *MemoryRepository) CreateModAudited(ctx context.Context, details *model.ModDetails, auditEntry *audit.Entry) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.mods[details.ID]; exists {
		return "", repository.ErrConflict
	}
	if err := m.recordAuditLocked(ctx, auditEntry); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	cp := cloneMod(*details)
	if cp.Status == "" {
		cp.Status = model.StatusPublished
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}
	m.mods[cp.ID] = cp
	m.versions[cp.ID] = make(map[string]model.ModVersionDetails)
	*details = cloneMod(cp)
	return cp.ID, nil
}

func (m *MemoryRepository) sortedModsLocked() []model.ModDetails {
	out := make([]model.ModDetails, 0, len(m.mods))
	for _, mod := range m.mods {
		cp := cloneMod(mod)
		m.resolveLatestLocked(&cp)
		out = append(out, cp)
	}
	slices.SortFunc(out, func(a, b model.ModDetails) int {
		if cmp := b.CreatedAt.Compare(a.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(b.ID, a.ID)
	})
	return out
}

func (m *MemoryRepository) GetModIds(after string, limit int) ([]string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all := m.sortedModsLocked()
	published := make([]model.ModDetails, 0, len(all))
	for _, mod := range all {
		if mod.Status == "" || mod.Status == model.StatusPublished {
			published = append(published, mod)
		}
	}
	start := 0
	if after != "" {
		found := false
		for i, mod := range published {
			if mod.ID == after {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return []string{}, "", nil
		}
	}
	if start >= len(published) {
		return []string{}, "", nil
	}
	end := min(start+limit, len(published))
	page := published[start:end]
	ids := make([]string, len(page))
	for i, mod := range page {
		ids[i] = mod.ID
	}
	next := ""
	if len(ids) > 0 {
		next = ids[len(ids)-1]
	}
	return ids, next, nil
}

func (m *MemoryRepository) ListMods(after string, limit int) ([]model.ModDetails, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sorted := m.sortedModsLocked()
	start := 0
	if after != "" {
		found := false
		for i, mod := range sorted {
			if mod.ID == after {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			return []model.ModDetails{}, "", nil
		}
	}
	if start >= len(sorted) {
		return []model.ModDetails{}, "", nil
	}
	end := min(start+limit, len(sorted))
	page := sorted[start:end]
	next := ""
	if len(page) > 0 {
		next = page[len(page)-1].ID
	}
	return page, next, nil
}

func (m *MemoryRepository) GetModDetails(modID string) (*model.ModDetails, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.mods[modID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	cp := cloneMod(mod)
	m.resolveLatestLocked(&cp)
	return &cp, nil
}

func (m *MemoryRepository) CreateModVersion(modID string, details *model.ModVersionDetails) (string, error) {
	return m.CreateModVersionAudited(context.Background(), modID, details, false, nil)
}

func (m *MemoryRepository) CreateModVersionWithLatest(modID string, details *model.ModVersionDetails, setLatest bool) (string, error) {
	return m.CreateModVersionAudited(context.Background(), modID, details, setLatest, nil)
}

func (m *MemoryRepository) CreateModVersionAudited(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry) (string, error) {
	return m.CreateModVersionAuthorized(ctx, modID, details, setLatest, auditEntry, nil)
}

func (m *MemoryRepository) CreateModVersionAuthorized(ctx context.Context, modID string, details *model.ModVersionDetails, setLatest bool, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.mods[modID]
	if !ok {
		return "", repository.ErrNotFound
	}
	if authorizeFn != nil {
		cpMod := cloneMod(mod)
		if err := authorizeFn(&cpMod); err != nil {
			return "", err
		}
	}
	vers := m.versions[modID]
	if vers == nil {
		vers = make(map[string]model.ModVersionDetails)
		m.versions[modID] = vers
	}
	for _, existing := range vers {
		if existing.VersionID == details.VersionID || existing.ID == details.ID {
			return "", repository.ErrConflict
		}
	}
	if err := m.recordAuditLocked(ctx, auditEntry); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	cp := cloneVersion(*details)
	cp.ModID = modID
	if cp.Status == "" {
		cp.Status = model.StatusPublished
	}
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	if cp.UpdatedAt.IsZero() {
		cp.UpdatedAt = now
	}
	vers[cp.ID] = cp
	if setLatest {
		id := cp.ID
		mod.LatestVersionID = &id
		mod.UpdatedAt = now
		m.mods[modID] = mod
	}
	*details = cloneVersion(cp)
	return cp.VersionID, nil
}

func (m *MemoryRepository) sortedVersionsLocked(modID string) []model.ModVersionDetails {
	vers := m.versions[modID]
	out := make([]model.ModVersionDetails, 0, len(vers))
	for _, v := range vers {
		out = append(out, cloneVersion(v))
	}
	slices.SortFunc(out, func(a, b model.ModVersionDetails) int {
		if cmp := a.CreatedAt.Compare(b.CreatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (m *MemoryRepository) GetModVersionIds(modID string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	vers := m.sortedVersionsLocked(modID)
	ids := make([]string, 0, len(vers))
	for _, v := range vers {
		if v.Status != model.StatusYanked {
			ids = append(ids, v.VersionID)
		}
	}
	return ids, nil
}

func (m *MemoryRepository) GetModVersionsAdmin(modID string) ([]model.ModVersionDetails, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.mods[modID]; !ok {
		return nil, repository.ErrNotFound
	}
	return m.sortedVersionsLocked(modID), nil
}

func (m *MemoryRepository) findVersionByExternalLocked(modID, versionID string) (model.ModVersionDetails, bool) {
	vers := m.versions[modID]
	for _, v := range vers {
		if v.VersionID == versionID {
			return v, true
		}
	}
	return model.ModVersionDetails{}, false
}

func (m *MemoryRepository) findVersionLocked(modID, versionID string) (model.ModVersionDetails, bool) {
	if v, ok := m.findVersionByExternalLocked(modID, versionID); ok {
		return v, true
	}
	vers := m.versions[modID]
	for _, v := range vers {
		if v.ID == versionID {
			return v, true
		}
	}
	return model.ModVersionDetails{}, false
}

func (m *MemoryRepository) GetModVersionDetails(modID, versionID string) (*model.ModVersionDetails, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.findVersionLocked(modID, versionID)
	if !ok {
		return nil, repository.ErrNotFound
	}
	cp := cloneVersion(v)
	return &cp, nil
}

func applyModUpdatesLocked(mod *model.ModDetails, updates map[string]any) {
	for k, v := range updates {
		switch k {
		case "name":
			mod.Name = v.(string)
		case "author":
			mod.Author = v.(string)
		case "description":
			mod.Description = v.(string)
		case "thumbnail_uri":
			if v == nil {
				mod.ThumbnailURI = nil
			} else {
				s := v.(string)
				mod.ThumbnailURI = &s
			}
		case "source_repo":
			if v == nil {
				mod.SourceRepo = nil
			} else {
				s := v.(string)
				mod.SourceRepo = &s
			}
		case "status":
			mod.Status = v.(string)
		case "allowed_oidc_ref_pattern":
			if v == nil {
				mod.AllowedOIDCRefPattern = nil
			} else {
				s := v.(string)
				mod.AllowedOIDCRefPattern = &s
			}
		case "approved_at":
			if v == nil {
				mod.ApprovedAt = nil
			} else {
				t := v.(time.Time)
				mod.ApprovedAt = &t
			}
		case "approved_by_account_id":
			if v == nil {
				mod.ApprovedByAccountID = nil
			} else {
				s := v.(string)
				mod.ApprovedByAccountID = &s
			}
		case "suspended_at":
			if v == nil {
				mod.SuspendedAt = nil
			} else {
				t := v.(time.Time)
				mod.SuspendedAt = &t
			}
		case "suspended_reason":
			if v == nil {
				mod.SuspendedReason = nil
			} else {
				s := v.(string)
				mod.SuspendedReason = &s
			}
		case "latest_version_id":
			if v == nil {
				mod.LatestVersionID = nil
			} else {
				s := v.(string)
				mod.LatestVersionID = &s
			}
		}
	}
}

func (m *MemoryRepository) UpdateMod(modID string, details *model.ModDetails) error {
	updates := map[string]any{}
	if details.Name != "" {
		updates["name"] = details.Name
	}
	if details.Author != "" {
		updates["author"] = details.Author
	}
	if details.Description != "" {
		updates["description"] = details.Description
	}
	if details.ThumbnailURI != nil {
		updates["thumbnail_uri"] = *details.ThumbnailURI
	}
	if details.SourceRepo != nil {
		updates["source_repo"] = *details.SourceRepo
	}
	if details.LatestVersionID != nil {
		updates["latest_version_id"] = *details.LatestVersionID
	}
	return m.UpdateModFields(modID, updates)
}

func (m *MemoryRepository) UpdateModFields(modID string, updates map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.mods[modID]
	if !ok {
		return repository.ErrNotFound
	}
	applyModUpdatesLocked(&mod, updates)
	mod.UpdatedAt = time.Now().UTC()
	m.mods[modID] = mod
	return nil
}

func (m *MemoryRepository) UpdateModAdmin(ctx context.Context, modID string, updates map[string]any, setLatestVersionRef *string, clearLatest bool, auditEntry *audit.Entry) (*model.ModDetails, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.mods[modID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	modCopy := cloneMod(mod)
	applyModUpdatesLocked(&modCopy, updates)
	if clearLatest {
		modCopy.LatestVersionID = nil
	} else if setLatestVersionRef != nil {
		ver, ok := m.findVersionLocked(modID, *setLatestVersionRef)
		if !ok {
			return nil, repository.ErrNotFound
		}
		if ver.Status == model.StatusYanked {
			return nil, repository.ErrInvalidState
		}
		id := ver.ID
		modCopy.LatestVersionID = &id
	}
	if err := m.recordAuditLocked(ctx, auditEntry); err != nil {
		return nil, err
	}
	modCopy.UpdatedAt = time.Now().UTC()
	m.mods[modID] = modCopy
	out := cloneMod(modCopy)
	m.resolveLatestLocked(&out)
	return &out, nil
}

func (m *MemoryRepository) UpdateModVersion(modID, versionID string, details *model.ModVersionDetails) error {
	updates := map[string]any{}
	if details.Dependencies != nil {
		updates["dependencies"] = details.Dependencies
	}
	if details.Features != nil {
		updates["features"] = details.Features
	}
	return m.UpdateModVersionFields(modID, versionID, updates)
}

func (m *MemoryRepository) UpdateModVersionFields(modID, versionID string, updates map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.findVersionLocked(modID, versionID)
	if !ok {
		return repository.ErrNotFound
	}
	for k, val := range updates {
		switch k {
		case "dependencies":
			v.Dependencies = val.(model.DependencyArray)
		case "features":
			v.Features = val.(model.Features)
		}
	}
	v.UpdatedAt = time.Now().UTC()
	m.versions[modID][v.ID] = v
	return nil
}

func (m *MemoryRepository) UpdateModVersionAdmin(ctx context.Context, modID, versionID string, updates map[string]any, setLatest, clearLatest bool, auditEntry *audit.Entry) (*model.ModVersionDetails, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.mods[modID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	v, ok := m.findVersionLocked(modID, versionID)
	if !ok {
		return nil, repository.ErrNotFound
	}
	if setLatest && v.Status == model.StatusYanked {
		return nil, repository.ErrInvalidState
	}
	if err := m.recordAuditLocked(ctx, auditEntry); err != nil {
		return nil, err
	}
	vCopy := cloneVersion(v)
	for k, val := range updates {
		switch k {
		case "dependencies":
			vCopy.Dependencies = val.(model.DependencyArray)
		case "features":
			vCopy.Features = val.(model.Features)
		}
	}
	now := time.Now().UTC()
	vCopy.UpdatedAt = now
	m.versions[modID][vCopy.ID] = vCopy
	if setLatest {
		id := vCopy.ID
		mod.LatestVersionID = &id
		mod.UpdatedAt = now
		m.mods[modID] = mod
	} else if clearLatest {
		mod.LatestVersionID = nil
		mod.UpdatedAt = now
		m.mods[modID] = mod
	}
	out := cloneVersion(vCopy)
	return &out, nil
}

func (m *MemoryRepository) recomputeLatestLocked(modID, excludeID string) {
	mod, ok := m.mods[modID]
	if !ok || mod.LatestVersionID == nil || *mod.LatestVersionID != excludeID {
		return
	}
	vers := m.sortedVersionsLocked(modID)
	var next *string
	for i := len(vers) - 1; i >= 0; i-- {
		if vers[i].ID != excludeID && vers[i].Status != model.StatusYanked {
			id := vers[i].ID
			next = &id
			break
		}
	}
	mod.LatestVersionID = next
	m.mods[modID] = mod
}

func (m *MemoryRepository) YankModVersion(modID, versionID string, now time.Time) (*model.ModVersionDetails, error) {
	return m.YankModVersionAudited(context.Background(), modID, versionID, now, nil)
}

func (m *MemoryRepository) YankModVersionAudited(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry) (*model.ModVersionDetails, error) {
	return m.YankModVersionAuthorized(ctx, modID, versionID, now, auditEntry, nil)
}

func (m *MemoryRepository) YankModVersionAuthorized(ctx context.Context, modID, versionID string, now time.Time, auditEntry *audit.Entry, authorizeFn func(*model.ModDetails) error) (*model.ModVersionDetails, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.mods[modID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if authorizeFn != nil {
		cpMod := cloneMod(mod)
		if err := authorizeFn(&cpMod); err != nil {
			return nil, err
		}
	}
	var v model.ModVersionDetails
	var found bool
	if authorizeFn != nil {
		v, found = m.findVersionByExternalLocked(modID, versionID)
	} else {
		v, found = m.findVersionLocked(modID, versionID)
	}
	if !found {
		return nil, repository.ErrNotFound
	}
	if err := m.recordAuditLocked(ctx, auditEntry); err != nil {
		return nil, err
	}
	v.Status = model.StatusYanked
	t := now.UTC()
	v.YankedAt = &t
	v.UpdatedAt = t
	m.versions[modID][v.ID] = v
	m.recomputeLatestLocked(modID, v.ID)
	cp := cloneVersion(v)
	return &cp, nil
}

func (m *MemoryRepository) DeleteMod(modID string) error {
	return m.DeleteModAudited(context.Background(), modID, nil)
}

func (m *MemoryRepository) DeleteModAudited(ctx context.Context, modID string, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.mods[modID]; !ok {
		return repository.ErrNotFound
	}
	if err := m.recordAuditLocked(ctx, auditEntry); err != nil {
		return err
	}
	delete(m.mods, modID)
	delete(m.versions, modID)
	return nil
}

func (m *MemoryRepository) DeleteModVersion(modID, versionID string) error {
	return m.DeleteModVersionAudited(context.Background(), modID, versionID, nil)
}

func (m *MemoryRepository) DeleteModVersionAudited(ctx context.Context, modID, versionID string, auditEntry *audit.Entry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.mods[modID]; !ok {
		return repository.ErrNotFound
	}
	v, ok := m.findVersionLocked(modID, versionID)
	if !ok {
		return repository.ErrNotFound
	}
	if err := m.recordAuditLocked(ctx, auditEntry); err != nil {
		return err
	}
	delete(m.versions[modID], v.ID)
	m.recomputeLatestLocked(modID, v.ID)
	return nil
}
