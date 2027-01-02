package fyned2d

import "time"

type deviceRecoveryState struct {
	lastAttempt         time.Time
	recovering          bool
	needsRecovery       bool
	needsDeviceRecreate bool
}

func (s *deviceRecoveryState) shouldFullRecover(hasDevice bool) bool {
	return !hasDevice || s.needsDeviceRecreate
}

func (s *deviceRecoveryState) beginSurfaceRetry(now time.Time, backoff time.Duration) bool {
	if s.recovering {
		return false
	}
	if !s.lastAttempt.IsZero() && now.Sub(s.lastAttempt) < backoff {
		return false
	}
	s.recovering = true
	s.lastAttempt = now
	return true
}

func (s *deviceRecoveryState) beginFullRecover(now time.Time, backoff time.Duration) bool {
	if s.recovering {
		return false
	}
	if !s.lastAttempt.IsZero() && now.Sub(s.lastAttempt) < backoff {
		s.needsRecovery = true
		s.needsDeviceRecreate = true
		return false
	}
	s.recovering = true
	s.lastAttempt = now
	return true
}

func (s *deviceRecoveryState) endAttempt() {
	s.recovering = false
}

func (s *deviceRecoveryState) finishDeviceFailure() {
	s.needsRecovery = true
	s.needsDeviceRecreate = true
}

func (s *deviceRecoveryState) finishSurfaces(allOK, sawDeviceLost bool) {
	if allOK {
		s.needsRecovery = false
		s.needsDeviceRecreate = false
		s.lastAttempt = time.Time{}
		return
	}
	s.needsRecovery = true
	s.needsDeviceRecreate = sawDeviceLost
}
