package voice

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ikafly144/au_mod_installer/v2/client/core/ports"
	"github.com/ikafly144/au_mod_installer/v2/client/discord"
	"github.com/ikafly144/au_mod_installer/v2/client/proximity"
)

func TestPreferences_RoundTripAndSanitize(t *testing.T) {
	store := ports.NewMemoryPreferencesStore()
	mgr := NewManager(store, nil, nil, nil, nil)

	// Invalid enum & JSON values fall back safely.
	store.SetString(prefVoiceInputMode, "invalid")
	store.SetString(prefVoiceNoiseMode, "invalid")
	store.SetString(prefVoiceUserVolumes, "{bad")
	store.SetString(prefVoiceUserMutes, "{bad")
	store.SetInt(prefVoicePTTDelayMs, -50)

	def := mgr.LoadPreferences()
	assert.Equal(t, proximity.InputModeVAD, def.InputMode)
	assert.Equal(t, discord.NoiseModeWebRTC, def.NoiseMode)
	assert.Equal(t, uint32(0), def.PTTReleaseDelayMs)
	assert.False(t, def.HostDefaultEnabled)
	assert.True(t, def.StereoEnabled)

	var notified []Preferences
	mgr.RegisterPrefsChanged(func(vp Preferences) {
		notified = append(notified, vp)
	})

	mgr.SaveHostDefault(true)
	require.Len(t, notified, 1)
	assert.True(t, notified[0].HostDefaultEnabled)
	assert.True(t, notified[0].HostDefaultPrompted)

	mgr.SaveUserVolume(12345, 75)
	mgr.SaveUserLocalMute(12345, true)
	got := mgr.LoadPreferences()
	assert.Equal(t, float32(75), got.UserPrefs.ParticipantVolumes[12345])
	assert.True(t, got.UserPrefs.LocalMuted[12345])

	mgr.SaveUserLocalMute(12345, false)
	got = mgr.LoadPreferences()
	assert.False(t, got.UserPrefs.LocalMuted[12345])
}

func TestManager_ConcurrentReapplyMuteAndShutdown(t *testing.T) {
	store := ports.NewMemoryPreferencesStore()
	mgr := NewManager(store, nil, nil, nil, nil)

	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(id uint64) {
			defer wg.Done()
			for range 20 {
				mgr.SaveUserLocalMute(id, true)
				mgr.reapplyStoredPreferences()
			}
		}(uint64(i + 1))
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		mgr.ShutdownSubsystem()
	}()
	wg.Wait()

	got := mgr.LoadPreferences()
	for i := range 8 {
		assert.True(t, got.UserPrefs.LocalMuted[uint64(i+1)])
	}
	assert.True(t, mgr.closed)
}
