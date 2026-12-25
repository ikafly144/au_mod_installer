package catalog

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ikafly144/au_mod_installer/v2/server/model"
	"github.com/ikafly144/au_mod_installer/v2/server/repository"
)

// MemoryRepository is a thread-safe in-memory repository.ModRepository for unit tests.
type MemoryRepository struct {
	mu       sync.Mutex
	mods     map[string]model.ModDetails
	versions map[string]map[string]model.ModVersionDetails // modID -> internalID -> version
}

// NewMemoryRepository creates an empty in-memory catalog repository.
func NewMemoryRepository() *MemoryRepository {
	return &MemoryRepository{
		mods:     make(map[string]model.ModDetails),
		versions: make(map[string]map[string]model.ModVersionDetails),
	}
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.mods[details.ID]; exists {
		return "", repository.ErrConflict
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
	mods, next, err := m.ListMods(after, limit)
	if err != nil {
		return nil, "", err
	}
	ids := make([]string, len(mods))
	for i, mod := range mods {
		ids[i] = mod.ID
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
	return m.CreateModVersionWithLatest(modID, details, false)
}

func (m *MemoryRepository) CreateModVersionWithLatest(modID string, details *model.ModVersionDetails, setLatest bool) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mod, ok := m.mods[modID]
	if !ok {
		return "", repository.ErrNotFound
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

func (m *MemoryRepository) findVersionLocked(modID, versionID string) (model.ModVersionDetails, bool) {
	vers := m.versions[modID]
	for _, v := range vers {
		if v.VersionID == versionID || v.ID == versionID {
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
		case "latest_version_id":
			if v == nil {
				mod.LatestVersionID = nil
			} else {
				s := v.(string)
				mod.LatestVersionID = &s
			}
		}
	}
	mod.UpdatedAt = time.Now().UTC()
	m.mods[modID] = mod
	return nil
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
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.findVersionLocked(modID, versionID)
	if !ok {
		return nil, repository.ErrNotFound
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
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.mods[modID]; !ok {
		return repository.ErrNotFound
	}
	delete(m.mods, modID)
	delete(m.versions, modID)
	return nil
}

func (m *MemoryRepository) DeleteModVersion(modID, versionID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.findVersionLocked(modID, versionID)
	if !ok {
		return repository.ErrNotFound
	}
	delete(m.versions[modID], v.ID)
	m.recomputeLatestLocked(modID, v.ID)
	return nil
}
