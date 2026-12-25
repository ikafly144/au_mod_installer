package uicommon

import (
	"encoding/xml"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscordClydeSquareResources(t *testing.T) {
	tests := []struct {
		name      string
		res       fyne.Resource
		wantColor string
	}{
		{name: "white", res: DiscordClydeWhiteResource(), wantColor: "#FFFFFF"},
		{name: "blurple", res: DiscordClydeBlurpleResource(), wantColor: "#5865F2"},
	}

	type svgDoc struct {
		XMLName xml.Name `xml:"svg"`
		ViewBox string   `xml:"viewBox,attr"`
		Group   struct {
			Transform string `xml:"transform,attr"`
			Path      struct {
				Fill string `xml:"fill,attr"`
				D    string `xml:"d,attr"`
			} `xml:"path"`
		} `xml:"g"`
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.NotNil(t, tt.res)
			assert.True(t, strings.HasSuffix(tt.res.Name(), ".svg"))

			var doc svgDoc
			require.NoError(t, xml.Unmarshal(tt.res.Content(), &doc))
			assert.Equal(t, "0 0 127.14 127.14", doc.ViewBox)
			assert.Equal(t, "translate(0, 15.39)", doc.Group.Transform)
			assert.Equal(t, tt.wantColor, doc.Group.Path.Fill)
			assert.Equal(t, discordClydePathData, doc.Group.Path.D)
		})
	}
}
