package launcher

import (
	"encoding/xml"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVoiceIconsValidSVGAndRender(t *testing.T) {
	test.NewTempApp(t)

	icons := []struct {
		name string
		res  fyne.Resource
		svg  string
	}{
		{"mic", voiceMicIcon, voiceMicIconSVG},
		{"mic_off", voiceMicOffIcon, voiceMicOffIconSVG},
		{"headphones", voiceHeadphonesIcon, voiceHeadphonesIconSVG},
		{"headphones_off", voiceHeadphonesOffIcon, voiceHeadphonesOffIconSVG},
		{"unconnected", voiceUnconnectedIcon, voiceUnconnectedIconSVG},
	}

	for _, tc := range icons {
		t.Run(tc.name, func(t *testing.T) {
			require.NotNil(t, tc.res)
			assert.NotEmpty(t, tc.res.Name())
			assert.NotEmpty(t, tc.res.Content())

			var root struct {
				XMLName xml.Name `xml:"svg"`
				ViewBox string   `xml:"viewBox,attr"`
			}
			require.NoError(t, xml.Unmarshal([]byte(tc.svg), &root))
			assert.Equal(t, "0 0 24 24", root.ViewBox)

			ic := widget.NewIcon(tc.res)
			require.NotNil(t, ic)
			img := canvas.NewImageFromResource(tc.res)
			img.Resize(fyne.NewSquareSize(24))
			img.Refresh()
		})
	}
}
