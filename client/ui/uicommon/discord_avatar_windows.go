//go:build windows

package uicommon

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	imagedraw "image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"

	discordsdk "github.com/ikafly144/discord_social_sdk"

	"github.com/ikafly144/au_mod_installer/v2/client/ui/uitheme"
)

const (
	maxAvatarResponseBytes = 4 << 20 // 4 MiB
	avatarRetryBackoff     = 60 * time.Second
)

var (
	discordStatusOnlineColor  = color.NRGBA{R: 0x23, G: 0xA5, B: 0x5A, A: 0xFF}
	discordStatusIdleColor    = color.NRGBA{R: 0xF0, G: 0xB2, B: 0x32, A: 0xFF}
	discordStatusDndColor     = color.NRGBA{R: 0xF2, G: 0x3F, B: 0x43, A: 0xFF}
	discordStatusOfflineColor = color.NRGBA{R: 0x80, G: 0x84, B: 0x8E, A: 0xFF}

	allowedAvatarHosts = map[string]string{
		"cdn.discordapp.com":   "cdn.discordapp.com",
		"media.discordapp.net": "media.discordapp.net",
	}
)

// DiscordStatusColor maps a Discord presence status to its indicator color.
func DiscordStatusColor(status discordsdk.StatusType) color.Color {
	switch status {
	case discordsdk.StatusTypeOnline:
		return discordStatusOnlineColor
	case discordsdk.StatusTypeIdle, discordsdk.StatusTypeStreaming:
		return discordStatusIdleColor
	case discordsdk.StatusTypeDnd:
		return discordStatusDndColor
	case discordsdk.StatusTypeOffline, discordsdk.StatusTypeInvisible:
		return discordStatusOfflineColor
	default:
		return discordStatusOfflineColor
	}
}

// DiscordStatusPriority sorts playing/joinable Mod of Us friends above other online and offline friends.
func DiscordStatusPriority(status discordsdk.StatusType, isPlayingModOfUs, canJoin, inSameSession bool) int {
	if isPlayingModOfUs {
		if inSameSession {
			return 0
		}
		if canJoin {
			return 1
		}
		return 2
	}
	switch status {
	case discordsdk.StatusTypeOnline:
		return 3
	case discordsdk.StatusTypeIdle, discordsdk.StatusTypeStreaming:
		return 4
	case discordsdk.StatusTypeDnd:
		return 5
	case discordsdk.StatusTypeOffline, discordsdk.StatusTypeInvisible:
		return 6
	default:
		return 7
	}
}

// DiscordAvatarCache caches decoded Discord avatars across the top bar and friends sidebar.
type DiscordAvatarCache struct {
	mu         sync.Mutex
	images     map[uint64]image.Image
	fetchedURL map[uint64]string
	retryAfter map[uint64]time.Time
	waiters    map[uint64][]func()
	client     *http.Client
	dispatch   func(func())
}

// NewDiscordAvatarCache constructs a thread-safe avatar cache with bounded HTTP fetches.
func NewDiscordAvatarCache() *DiscordAvatarCache {
	return &DiscordAvatarCache{
		images:     make(map[uint64]image.Image),
		fetchedURL: make(map[uint64]string),
		retryAfter: make(map[uint64]time.Time),
		waiters:    make(map[uint64][]func()),
		dispatch:   fyne.Do,
		client: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return fmt.Errorf("too many redirects")
				}
				if _, err := canonicalAvatarURL(req.URL.String()); err != nil {
					return err
				}
				return nil
			},
		},
	}
}

// canonicalAvatarURL validates and rebuilds an HTTPS Discord CDN URL using an allowlisted host constant.
func canonicalAvatarURL(rawURL string) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", fmt.Errorf("disallowed avatar scheme %q", parsed.Scheme)
	}
	if parsed.User != nil {
		return "", fmt.Errorf("userinfo not allowed in avatar URL")
	}
	canonicalHost, ok := allowedAvatarHosts[strings.ToLower(parsed.Hostname())]
	if !ok {
		return "", fmt.Errorf("disallowed avatar host %q", parsed.Hostname())
	}
	cleanPath := path.Clean("/" + strings.TrimPrefix(parsed.Path, "/"))
	if strings.Contains(cleanPath, "..") {
		return "", fmt.Errorf("invalid avatar path")
	}
	out := &url.URL{
		Scheme:   "https",
		Host:     canonicalHost,
		Path:     cleanPath,
		RawQuery: parsed.RawQuery,
	}
	return out.String(), nil
}

// Image returns the cached avatar image for userID, or a placeholder of fallbackSize.
func (c *DiscordAvatarCache) Image(userID uint64, fallbackSize int) image.Image {
	if fallbackSize <= 0 {
		fallbackSize = 32
	}
	if c == nil || userID == 0 {
		return placeholderAvatarImage(fallbackSize)
	}
	c.mu.Lock()
	img := c.images[userID]
	c.mu.Unlock()
	if img == nil {
		return placeholderAvatarImage(fallbackSize)
	}
	return img
}

// RefreshCanvas updates target with the cached avatar or placeholder.
func (c *DiscordAvatarCache) RefreshCanvas(target *canvas.Image, userID uint64, fallbackSize int) {
	target.Image = c.Image(userID, fallbackSize)
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

// EnsureLoaded asynchronously fetches and decodes a Discord avatar if not already cached or in flight.
// Callers arriving while a download is already in flight are queued and all notified on completion.
func (c *DiscordAvatarCache) EnsureLoaded(userID uint64, avatarURL string, onLoaded func()) {
	if c == nil || userID == 0 {
		return
	}
	safeURL, err := canonicalAvatarURL(avatarURL)
	if err != nil {
		if strings.TrimSpace(avatarURL) != "" {
			slog.Debug("Skipping disallowed Discord avatar URL", "userID", userID, "error", err)
		}
		return
	}
	c.ensureLoadedURL(userID, safeURL, onLoaded)
}

func (c *DiscordAvatarCache) ensureLoadedURL(userID uint64, safeURL string, onLoaded func()) {
	now := time.Now()
	c.mu.Lock()
	if c.fetchedURL[userID] == safeURL {
		c.mu.Unlock()
		return
	}
	if existing, inFlight := c.waiters[userID]; inFlight {
		if onLoaded != nil {
			c.waiters[userID] = append(existing, onLoaded)
		}
		c.mu.Unlock()
		return
	}
	if until, ok := c.retryAfter[userID]; ok && now.Before(until) {
		c.mu.Unlock()
		return
	}
	var list []func()
	if onLoaded != nil {
		list = []func(){onLoaded}
	}
	c.waiters[userID] = list
	c.mu.Unlock()

	go func(targetUserID uint64, targetURL string) {
		resp, err := c.client.Get(targetURL)
		var decoded image.Image
		if err == nil {
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				err = fmt.Errorf("unexpected status %d", resp.StatusCode)
			} else {
				limited := io.LimitReader(resp.Body, maxAvatarResponseBytes+1)
				data, readErr := io.ReadAll(limited)
				if readErr != nil {
					err = readErr
				} else if len(data) > maxAvatarResponseBytes {
					err = fmt.Errorf("avatar exceeds %d bytes", maxAvatarResponseBytes)
				} else {
					decoded, _, err = image.Decode(bytes.NewReader(data))
					if err == nil {
						decoded = cropSquareImage(decoded)
					}
				}
			}
		}
		if err != nil {
			slog.Debug("Failed to load Discord avatar", "userID", targetUserID, "error", err)
		}

		c.mu.Lock()
		callbacks := c.waiters[targetUserID]
		delete(c.waiters, targetUserID)
		if decoded != nil {
			c.images[targetUserID] = decoded
			c.fetchedURL[targetUserID] = targetURL
			delete(c.retryAfter, targetUserID)
		} else {
			c.retryAfter[targetUserID] = time.Now().Add(avatarRetryBackoff)
		}
		dispatch := c.dispatch
		c.mu.Unlock()

		if decoded != nil && len(callbacks) > 0 {
			if dispatch == nil {
				dispatch = fyne.Do
			}
			dispatch(func() {
				for _, cb := range callbacks {
					cb()
				}
			})
		}
	}(userID, safeURL)
}

// NewDiscordAvatarWidget builds a square Discord avatar with a bottom-right status indicator dot.
func NewDiscordAvatarWidget(cache *DiscordAvatarCache, userID uint64, avatarURL string, status discordsdk.StatusType, avatarSize, statusSize float32) fyne.CanvasObject {
	avatarBg := canvas.NewRectangle(theme.Color(theme.ColorNameInputBackground))
	avatarBg.CornerRadius = uitheme.IconCornerRadius
	avatarBg.SetMinSize(fyne.NewSquareSize(avatarSize))

	avatar := canvas.NewImageFromImage(placeholderAvatarImage(int(avatarSize)))
	avatar.CornerRadius = uitheme.IconCornerRadius
	avatar.SetMinSize(fyne.NewSquareSize(avatarSize))
	avatar.FillMode = canvas.ImageFillContain

	statusDot := canvas.NewCircle(DiscordStatusColor(status))
	statusDot.StrokeColor = theme.Color(theme.ColorNameBackground)
	statusDot.StrokeWidth = 2

	if cache != nil && userID != 0 {
		cache.RefreshCanvas(avatar, userID, int(avatarSize))
		cache.EnsureLoaded(userID, avatarURL, func() {
			cache.RefreshCanvas(avatar, userID, int(avatarSize))
		})
	}

	return container.New(&discordAvatarLayout{
		avatarSize: avatarSize,
		statusSize: statusSize,
		inset:      1,
	}, avatarBg, avatar, statusDot)
}

type discordAvatarLayout struct {
	avatarSize float32
	statusSize float32
	inset      float32
}

func (l *discordAvatarLayout) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	if len(objects) < 3 {
		return
	}
	bg, avatar, status := objects[0], objects[1], objects[2]

	side := min(size.Width, size.Height)
	if l.avatarSize > 0 && side > l.avatarSize {
		side = l.avatarSize
	}
	if side < 0 {
		side = 0
	}
	offsetX := (size.Width - side) / 2
	offsetY := (size.Height - side) / 2
	square := fyne.NewSquareSize(side)
	origin := fyne.NewPos(offsetX, offsetY)

	bg.Move(origin)
	bg.Resize(square)
	avatar.Move(origin)
	avatar.Resize(square)

	dotSize := min(l.statusSize, side)
	if dotSize <= 0 {
		dotSize = side
	}
	status.Resize(fyne.NewSquareSize(dotSize))
	status.Move(fyne.NewPos(
		offsetX+side-dotSize-l.inset,
		offsetY+side-dotSize-l.inset,
	))
}

func (l *discordAvatarLayout) MinSize(objects []fyne.CanvasObject) fyne.Size {
	if l.avatarSize > 0 {
		return fyne.NewSquareSize(l.avatarSize)
	}
	if len(objects) == 0 {
		return fyne.NewSize(0, 0)
	}
	return objects[0].MinSize()
}

func placeholderAvatarImage(size int) image.Image {
	if size <= 0 {
		size = 1
	}
	return image.NewPaletted(image.Rect(0, 0, size, size), color.Palette{theme.Color(theme.ColorNameInputBorder)})
}

func cropSquareImage(src image.Image) image.Image {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return placeholderAvatarImage(1)
	}
	side := min(w, h)
	startX := bounds.Min.X + (w-side)/2
	startY := bounds.Min.Y + (h-side)/2
	dstRect := image.Rect(0, 0, side, side)
	dst := image.NewRGBA(dstRect)
	imagedraw.Draw(dst, dstRect, src, image.Point{X: startX, Y: startY}, imagedraw.Src)
	return dst
}
