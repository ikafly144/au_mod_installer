//go:build windows

package uicommon

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDiscordAvatarLayoutStaysSquare(t *testing.T) {
	tests := []struct {
		name       string
		avatarSize float32
		statusSize float32
		inset      float32
		allocated  fyne.Size
		wantOrigin fyne.Position
		wantSquare fyne.Size
		wantDotPos fyne.Position
		wantDotSz  fyne.Size
	}{
		{
			name:       "tall border row centers square vertically",
			avatarSize: 34,
			statusSize: 11,
			inset:      1,
			allocated:  fyne.NewSize(34, 60),
			wantOrigin: fyne.NewPos(0, 13),
			wantSquare: fyne.NewSquareSize(34),
			wantDotPos: fyne.NewPos(22, 35),
			wantDotSz:  fyne.NewSquareSize(11),
		},
		{
			name:       "wide container centers square horizontally",
			avatarSize: 34,
			statusSize: 11,
			inset:      1,
			allocated:  fyne.NewSize(60, 34),
			wantOrigin: fyne.NewPos(13, 0),
			wantSquare: fyne.NewSquareSize(34),
			wantDotPos: fyne.NewPos(35, 22),
			wantDotSz:  fyne.NewSquareSize(11),
		},
		{
			name:       "oversized container caps square at avatarSize",
			avatarSize: 34,
			statusSize: 11,
			inset:      1,
			allocated:  fyne.NewSize(80, 80),
			wantOrigin: fyne.NewPos(23, 23),
			wantSquare: fyne.NewSquareSize(34),
			wantDotPos: fyne.NewPos(45, 45),
			wantDotSz:  fyne.NewSquareSize(11),
		},
		{
			name:       "smaller container shrinks square and dot",
			avatarSize: 34,
			statusSize: 28,
			inset:      1,
			allocated:  fyne.NewSize(20, 20),
			wantOrigin: fyne.NewPos(0, 0),
			wantSquare: fyne.NewSquareSize(20),
			wantDotPos: fyne.NewPos(-1, -1),
			wantDotSz:  fyne.NewSquareSize(20),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			bg := canvas.NewRectangle(color.Black)
			avatar := canvas.NewRectangle(color.White)
			dot := canvas.NewCircle(color.RGBA{R: 0, G: 255, B: 0, A: 255})
			objs := []fyne.CanvasObject{bg, avatar, dot}

			l := &discordAvatarLayout{
				avatarSize: tt.avatarSize,
				statusSize: tt.statusSize,
				inset:      tt.inset,
			}
			assert.Equal(t, fyne.NewSquareSize(tt.avatarSize), l.MinSize(objs))

			l.Layout(objs, tt.allocated)
			assert.Equal(t, tt.wantOrigin, bg.Position())
			assert.Equal(t, tt.wantSquare, bg.Size())
			assert.Equal(t, tt.wantOrigin, avatar.Position())
			assert.Equal(t, tt.wantSquare, avatar.Size())
			assert.Equal(t, tt.wantDotPos, dot.Position())
			assert.Equal(t, tt.wantDotSz, dot.Size())
		})
	}
}

func TestDiscordAvatarCacheNotifiesAllWaiters(t *testing.T) {
	var pngBuf bytes.Buffer
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	require.NoError(t, png.Encode(&pngBuf, img))
	pngBytes := pngBuf.Bytes()

	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(pngBytes)
	}))
	defer srv.Close()

	done := make(chan struct{})
	cache := NewDiscordAvatarCache()
	cache.client = srv.Client()
	cache.dispatch = func(fn func()) {
		fn()
		close(done)
	}

	var mu sync.Mutex
	calls := 0
	cb1 := func() { mu.Lock(); calls++; mu.Unlock() }
	cb2 := func() { mu.Lock(); calls++; mu.Unlock() }

	cache.ensureLoadedURL(42, srv.URL+"/avatar.png", cb1)
	<-started
	cache.ensureLoadedURL(42, srv.URL+"/avatar.png", cb2)
	close(release)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for avatar callbacks")
	}

	mu.Lock()
	assert.Equal(t, 2, calls)
	mu.Unlock()
	assert.Equal(t, image.Pt(2, 2), cache.Image(42, 32).Bounds().Size())
}
