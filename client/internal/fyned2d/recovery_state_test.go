package fyned2d

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestDeviceRecoveryState_DeviceFailureBackoff(t *testing.T) {
	var s deviceRecoveryState
	t0 := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	backoff := 250 * time.Millisecond

	assert.True(t, s.beginFullRecover(t0, backoff))
	s.finishDeviceFailure()
	s.endAttempt()

	assert.True(t, s.needsRecovery)
	assert.True(t, s.shouldFullRecover(false))
	assert.False(t, s.beginFullRecover(t0.Add(100*time.Millisecond), backoff))
	assert.True(t, s.beginFullRecover(t0.Add(backoff), backoff))
	s.endAttempt()
}

func TestDeviceRecoveryState_TransientSurfaceErrorStaysSurfaceOnly(t *testing.T) {
	var s deviceRecoveryState
	t0 := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	backoff := 250 * time.Millisecond

	assert.True(t, s.beginFullRecover(t0, backoff))
	s.finishSurfaces(false, false)
	s.endAttempt()

	assert.True(t, s.needsRecovery)
	assert.False(t, s.shouldFullRecover(true))
	assert.False(t, s.beginSurfaceRetry(t0.Add(100*time.Millisecond), backoff))
	assert.True(t, s.beginSurfaceRetry(t0.Add(backoff), backoff))
	s.endAttempt()
}

func TestDeviceRecoveryState_DeviceLostSurfaceEscalatesAfterBackoff(t *testing.T) {
	var s deviceRecoveryState
	t0 := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	backoff := 250 * time.Millisecond

	// NewDevice succeeded, NewSurface returned ErrDeviceLost.
	assert.True(t, s.beginFullRecover(t0, backoff))
	s.finishSurfaces(false, true)
	s.endAttempt()

	assert.True(t, s.needsRecovery)
	assert.True(t, s.shouldFullRecover(true))
	assert.False(t, s.beginFullRecover(t0.Add(100*time.Millisecond), backoff))
	assert.True(t, s.beginFullRecover(t0.Add(backoff), backoff))
	s.endAttempt()
}

func TestDeviceRecoveryState_SurfaceRetryDeviceLostSwitchesToFullRecover(t *testing.T) {
	var s deviceRecoveryState
	t0 := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	backoff := 250 * time.Millisecond

	// Start in transient surface-only retry state.
	assert.True(t, s.beginFullRecover(t0, backoff))
	s.finishSurfaces(false, false)
	s.endAttempt()
	assert.False(t, s.shouldFullRecover(true))

	// Surface retry encounters ErrDeviceLost.
	t1 := t0.Add(backoff)
	assert.True(t, s.beginSurfaceRetry(t1, backoff))
	s.finishSurfaces(false, true)
	s.endAttempt()

	assert.True(t, s.needsRecovery)
	assert.True(t, s.shouldFullRecover(true))
	assert.False(t, s.beginFullRecover(t1.Add(100*time.Millisecond), backoff))
	assert.True(t, s.beginFullRecover(t1.Add(backoff), backoff))
	s.endAttempt()
}

func TestDeviceRecoveryState_ThrottledFullRecoverMarksRecreate(t *testing.T) {
	var s deviceRecoveryState
	t0 := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	backoff := 250 * time.Millisecond

	assert.True(t, s.beginSurfaceRetry(t0, backoff))
	s.finishSurfaces(false, false)
	s.endAttempt()
	assert.False(t, s.shouldFullRecover(true))

	assert.False(t, s.beginFullRecover(t0.Add(50*time.Millisecond), backoff))
	assert.True(t, s.needsRecovery)
	assert.True(t, s.shouldFullRecover(true))
}

func TestDeviceRecoveryState_SuccessResetsStateAndBackoff(t *testing.T) {
	var s deviceRecoveryState
	t0 := time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC)
	backoff := 250 * time.Millisecond

	assert.True(t, s.beginFullRecover(t0, backoff))
	s.finishSurfaces(true, false)
	s.endAttempt()

	assert.False(t, s.needsRecovery)
	assert.False(t, s.needsDeviceRecreate)
	assert.True(t, s.lastAttempt.IsZero())
	assert.True(t, s.beginFullRecover(t0.Add(10*time.Millisecond), backoff))
	s.endAttempt()
}
