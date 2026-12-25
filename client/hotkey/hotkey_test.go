package hotkey

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAndFormatBinding(t *testing.T) {
	cases := []struct {
		input    string
		expected string
		mods     ModifierMask
		vk       uint32
	}{
		{"ctrl+shift+m", "Ctrl+Shift+M", ModCtrl | ModShift, 'M'},
		{"Alt+F9", "Alt+F9", ModAlt, vkF1 + 8},
		{"v", "V", 0, 'V'},
		{"mouse4", "Mouse4", 0, vkXButton1},
		{"Ctrl+Mouse5", "Ctrl+Mouse5", ModCtrl, vkXButton2},
		{"Space", "Space", 0, vkSpace},
	}
	for _, tc := range cases {
		b, err := ParseBinding(tc.input)
		require.NoError(t, err, tc.input)
		assert.Equal(t, tc.mods, b.Modifiers)
		assert.Equal(t, tc.vk, b.VK)
		assert.Equal(t, tc.expected, b.String())
	}

	empty, err := ParseBinding("   ")
	require.NoError(t, err)
	assert.True(t, empty.IsEmpty())
	assert.Equal(t, "", empty.String())

	_, err = ParseBinding("Ctrl+")
	assert.Error(t, err)
	_, err = ParseBinding("Ctrl+A+B")
	assert.Error(t, err)
	_, err = ParseBinding("NotARealKey")
	assert.Error(t, err)
}

func TestStateTrackerAndMatching(t *testing.T) {
	var tracker StateTracker

	// Initial release
	m, d, pCh, pAct := tracker.Update(false, false, false)
	assert.False(t, m)
	assert.False(t, d)
	assert.False(t, pCh)
	assert.False(t, pAct)

	// Rising edge on mute + PTT press
	m, d, pCh, pAct = tracker.Update(true, false, true)
	assert.True(t, m)
	assert.False(t, d)
	assert.True(t, pCh)
	assert.True(t, pAct)

	// Holding keys should NOT re-fire toggle, nor emit pttChanged
	m, d, pCh, pAct = tracker.Update(true, false, true)
	assert.False(t, m)
	assert.False(t, d)
	assert.False(t, pCh)
	assert.True(t, pAct)

	// Releasing PTT emits pttChanged with pttActive=false
	m, d, pCh, pAct = tracker.Update(false, true, false)
	assert.False(t, m)
	assert.True(t, d)
	assert.True(t, pCh)
	assert.False(t, pAct)

	// Toggle requires exact modifier match, Hold allows extra modifiers when unbound modifiers == 0
	single, _ := ParseBinding("M")
	assert.True(t, MatchesToggle(single, 0, true))
	assert.False(t, MatchesToggle(single, ModCtrl, true))
	assert.True(t, MatchesHold(single, ModShift, true))

	combo, _ := ParseBinding("Ctrl+M")
	assert.True(t, MatchesToggle(combo, ModCtrl, true))
	assert.False(t, MatchesToggle(combo, 0, true))
	assert.True(t, MatchesHold(combo, ModCtrl|ModShift, true))
}

func TestKeyStateAndEvaluateBindings(t *testing.T) {
	muteBind, err := ParseBinding("Ctrl+M")
	require.NoError(t, err)
	deafBind, err := ParseBinding("Alt+D")
	require.NoError(t, err)
	pttBind, err := ParseBinding("Mouse4")
	require.NoError(t, err)

	cfg := Config{
		ToggleMute:   muteBind,
		ToggleDeafen: deafBind,
		PushToTalk:   pttBind,
	}

	var state KeyState
	var tracker StateTracker

	// Press both left and right Ctrl; releasing only left Ctrl keeps ModCtrl active.
	state.Set(vkLControl, true)
	state.Set(vkRControl, true)
	assert.Equal(t, ModCtrl, state.Modifiers())
	state.Set(vkLControl, false)
	assert.Equal(t, ModCtrl, state.Modifiers())

	// Press M while RCtrl is held -> fires ToggleMute once.
	state.Set('M', true)
	m, d, pCh, pAct := evaluateBindings(cfg, &state, &tracker)
	assert.True(t, m)
	assert.False(t, d)
	assert.False(t, pCh)
	assert.False(t, pAct)

	// OS key repeat on M -> does not re-fire ToggleMute.
	state.Set('M', true)
	m, d, pCh, pAct = evaluateBindings(cfg, &state, &tracker)
	assert.False(t, m)
	assert.False(t, d)
	assert.False(t, pCh)
	assert.False(t, pAct)

	// Mouse4 press activates PTT even while RCtrl is held.
	state.Set(vkXButton1, true)
	m, d, pCh, pAct = evaluateBindings(cfg, &state, &tracker)
	assert.False(t, m)
	assert.False(t, d)
	assert.True(t, pCh)
	assert.True(t, pAct)

	// Mouse4 release deactivates PTT.
	state.Set(vkXButton1, false)
	m, d, pCh, pAct = evaluateBindings(cfg, &state, &tracker)
	assert.False(t, m)
	assert.False(t, d)
	assert.True(t, pCh)
	assert.False(t, pAct)

	// Reset clears all pressed keys and modifiers.
	state.Reset()
	assert.Equal(t, ModifierMask(0), state.Modifiers())
	assert.False(t, state.IsDown('M'))
	assert.False(t, state.IsDown(vkRControl))
}

func TestResetKeyAndTrackerReportsActivePTT(t *testing.T) {
	pttBind, err := ParseBinding("Ctrl+V")
	require.NoError(t, err)
	cfg := Config{PushToTalk: pttBind}

	var state KeyState
	var tracker StateTracker

	state.Set(vkLControl, true)
	state.Set('V', true)
	_, _, pCh, pAct := evaluateBindings(cfg, &state, &tracker)
	assert.True(t, pCh)
	assert.True(t, pAct)

	// Reset while PTT is held reports wasPTT=true and clears both key state and tracker.
	assert.True(t, resetKeyAndTracker(&state, &tracker))
	assert.Equal(t, ModifierMask(0), state.Modifiers())
	assert.False(t, state.IsDown('V'))
	assert.False(t, resetKeyAndTracker(&state, &tracker))

	// After reset, pressing Ctrl+V again activates PTT cleanly (not stuck).
	state.Set(vkLControl, true)
	state.Set('V', true)
	_, _, pCh, pAct = evaluateBindings(cfg, &state, &tracker)
	assert.True(t, pCh)
	assert.True(t, pAct)
}

func TestIsPrimaryCaptureVK(t *testing.T) {
	assert.True(t, isPrimaryCaptureVK('A'))
	assert.True(t, isPrimaryCaptureVK('9'))
	assert.True(t, isPrimaryCaptureVK(vkF1))
	assert.True(t, isPrimaryCaptureVK(vkNumpad0+5))
	assert.True(t, isPrimaryCaptureVK(vkSpace))
	assert.True(t, isPrimaryCaptureVK(vkMButton))
	assert.True(t, isPrimaryCaptureVK(vkXButton1))
	assert.True(t, isPrimaryCaptureVK(vkXButton2))

	assert.False(t, isPrimaryCaptureVK(vkLControl))
	assert.False(t, isPrimaryCaptureVK(vkRShift))
	assert.False(t, isPrimaryCaptureVK(vkMenu))
	assert.False(t, isPrimaryCaptureVK(vkEscape))
	assert.False(t, isPrimaryCaptureVK(vkLButton))
	assert.False(t, isPrimaryCaptureVK(vkRButton))
	assert.False(t, isPrimaryCaptureVK(0))
}
