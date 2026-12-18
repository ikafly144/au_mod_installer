//go:build !windows

package hotkey

import "context"

// Manager is a no-op stub on non-Windows platforms.
type Manager struct{}

// NewManager creates a no-op Manager on non-Windows platforms.
func NewManager(cfg Config) *Manager { return &Manager{} }

// UpdateConfig is a no-op on non-Windows platforms.
func (m *Manager) UpdateConfig(cfg Config) {}

// Close is a no-op on non-Windows platforms.
func (m *Manager) Close() {}

// CaptureNextBinding returns an empty binding on non-Windows platforms.
func CaptureNextBinding(ctx context.Context) (Binding, error) {
	return Binding{}, nil
}
