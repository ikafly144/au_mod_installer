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
