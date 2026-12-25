package core

import (
	"context"
	"log/slog"
	"sync"
	"time"

	commonrest "github.com/ikafly144/au_mod_installer/v2/common/rest"
)

const (
	flagsPollInterval   = 10 * time.Minute
	flagsRequestTimeout = 15 * time.Second
)

// FlagSnapshot holds evaluated server feature flags relevant to the launcher UI and VC controller.
type FlagSnapshot struct {
	HostVCEnabled      bool
	GuestVCJoinEnabled bool
	Loaded             bool
}

func defaultFlagSnapshot() FlagSnapshot {
	return FlagSnapshot{
		HostVCEnabled:      false,
		GuestVCJoinEnabled: true,
		Loaded:             false,
	}
}

type flagsState struct {
	mu            sync.RWMutex
	initialized   bool
	simulatorMode bool
	snapshot      FlagSnapshot
	etag          string
	listeners     map[int]func(FlagSnapshot)
	nextID        int
}

// SetSimulatorMode bypasses server flag overrides on Proximity while running the local simulator.
func (a *App) SetSimulatorMode(enabled bool) {
	a.flags.mu.Lock()
	a.flags.simulatorMode = enabled
	a.flags.mu.Unlock()
	if enabled && a.Proximity != nil {
		a.Proximity.SetHostVCFlagAllowed(true)
		a.Proximity.SetGuestVCJoinFlagAllowed(true)
	}
}

func (a *App) initFlagsState() {
	a.flags.mu.Lock()
	if !a.flags.initialized {
		a.flags.snapshot = defaultFlagSnapshot()
		a.flags.initialized = true
	}
	a.flags.mu.Unlock()
}

// FlagSnapshot returns the latest evaluated feature flag snapshot (fail-closed before first fetch).
func (a *App) FlagSnapshot() FlagSnapshot {
	a.flags.mu.RLock()
	defer a.flags.mu.RUnlock()
	if !a.flags.initialized {
		return defaultFlagSnapshot()
	}
	return a.flags.snapshot
}

// IsHostVCAllowed reports whether the account is currently allowed to enable proximity VC as host.
func (a *App) IsHostVCAllowed() bool {
	return a.FlagSnapshot().HostVCEnabled
}

// IsGuestVCJoinAllowed reports whether joining VC-enabled rooms as a guest is globally enabled.
func (a *App) IsGuestVCJoinAllowed() bool {
	return a.FlagSnapshot().GuestVCJoinEnabled
}

// AddFlagsListener subscribes to flag snapshot updates and immediately invokes cb with the current snapshot.
func (a *App) AddFlagsListener(cb func(FlagSnapshot)) int {
	if cb == nil {
		return 0
	}
	a.flags.mu.Lock()
	if !a.flags.initialized {
		a.flags.snapshot = defaultFlagSnapshot()
		a.flags.initialized = true
	}
	if a.flags.listeners == nil {
		a.flags.listeners = make(map[int]func(FlagSnapshot))
	}
	a.flags.nextID++
	id := a.flags.nextID
	a.flags.listeners[id] = cb
	snap := a.flags.snapshot
	a.flags.mu.Unlock()

	cb(snap)
	return id
}

// RemoveFlagsListener unregisters a previously registered flag listener.
func (a *App) RemoveFlagsListener(id int) {
	if id == 0 {
		return
	}
	a.flags.mu.Lock()
	delete(a.flags.listeners, id)
	a.flags.mu.Unlock()
}

// RefreshFlags fetches feature flags from the server using If-None-Match ETag caching.
func (a *App) RefreshFlags(ctx context.Context) error {
	if a == nil || a.Rest == nil {
		return nil
	}
	a.flags.mu.RLock()
	etag := a.flags.etag
	a.flags.mu.RUnlock()

	resp, newETag, notModified, err := a.Rest.GetFlags(ctx, etag)
	if err != nil {
		return err
	}
	if notModified {
		a.flags.mu.Lock()
		if newETag != "" {
			a.flags.etag = newETag
		}
		if !a.flags.initialized {
			a.flags.snapshot = defaultFlagSnapshot()
			a.flags.initialized = true
		}
		snap := a.flags.snapshot
		simMode := a.flags.simulatorMode
		a.flags.mu.Unlock()
		if !simMode && a.Proximity != nil {
			a.Proximity.SetHostVCFlagAllowed(snap.HostVCEnabled)
			a.Proximity.SetGuestVCJoinFlagAllowed(snap.GuestVCJoinEnabled)
		}
		return nil
	}
	if resp == nil {
		slog.Warn("RefreshFlags: server returned nil response")
		return nil
	}

	next := defaultFlagSnapshot()
	next.Loaded = true
	slog.Debug("RefreshFlags: received flags", "etag", newETag, "flags", resp.Flags, "accountID", resp.AccountID)
	if f, ok := resp.Flags[commonrest.FlagProximityVoiceHostEnabled]; ok {
		slog.Debug("FlagProximityVoiceHostEnabled", "enabled", f.Enabled, "variant", f.Variant)
		next.HostVCEnabled = f.Enabled
	}
	if f, ok := resp.Flags[commonrest.FlagProximityVoiceGuestJoinEnabled]; ok {
		slog.Debug("FlagProximityVoiceGuestJoinEnabled", "enabled", f.Enabled, "variant", f.Variant)
		next.GuestVCJoinEnabled = f.Enabled
	}

	a.flags.mu.Lock()
	prev := a.flags.snapshot
	wasInit := a.flags.initialized
	a.flags.snapshot = next
	a.flags.initialized = true
	if newETag != "" {
		a.flags.etag = newETag
	}
	changed := !wasInit || prev != next
	var listeners []func(FlagSnapshot)
	if changed && len(a.flags.listeners) > 0 {
		listeners = make([]func(FlagSnapshot), 0, len(a.flags.listeners))
		for _, cb := range a.flags.listeners {
			listeners = append(listeners, cb)
		}
	}
	simMode := a.flags.simulatorMode
	a.flags.mu.Unlock()

	if !simMode && a.Proximity != nil {
		a.Proximity.SetHostVCFlagAllowed(next.HostVCEnabled)
		a.Proximity.SetGuestVCJoinFlagAllowed(next.GuestVCJoinEnabled)
	}
	for _, cb := range listeners {
		cb(next)
	}
	return nil
}

// StartFlagsPolling refreshes flags immediately in the background and polls every 10 minutes.
func (a *App) StartFlagsPolling(ctx context.Context) {
	if a == nil || a.Rest == nil {
		return
	}
	go func() {
		fetch := func() {
			reqCtx, cancel := context.WithTimeout(ctx, flagsRequestTimeout)
			defer cancel()
			if err := a.RefreshFlags(reqCtx); err != nil && ctx.Err() == nil {
				slog.Warn("Failed to refresh feature flags", "error", err)
			}
		}
		fetch()

		ticker := time.NewTicker(flagsPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				fetch()
			}
		}
	}()
}
