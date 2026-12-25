//go:build windows

package launcher

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	imagedraw "image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"log/slog"
	"os"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/lang"
	"fyne.io/fyne/v2/theme"

	"uuid"

	"github.com/ikafly144/au_mod_installer/v2/pkg/profile"
)

func (l *Launcher) pickProfileIconFromExplorer() ([]byte, error) {
	path, err := l.state.ExplorerOpenFile(lang.LocalizeKey("profile.icon.select_dialog_title", "Profile Icon"), "*.png;*.jpg;*.jpeg;*.gif")
	if err != nil {
		slog.Info("File selection cancelled or failed", "error", err)
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	decoded, _, err := image.Decode(f)
	if err != nil {
		return nil, errors.New(lang.LocalizeKey("profile.icon.invalid", "Selected file is not a valid image."))
	}

	iconPNG, err := encodeSquarePNG(decoded)
	if err != nil {
		return nil, err
	}
	return iconPNG, nil
}

func (l *Launcher) profileIconPNGFromModThumbnail(modID string) ([]byte, error) {
	if modID == "" {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_unavailable", "MOD thumbnail is unavailable."))
	}

	l.modThumbMu.Lock()
	cached := l.modThumbnailImageCache[modID]
	l.modThumbMu.Unlock()
	if cached != nil {
		return encodeSquarePNG(cached)
	}
	if l.state.Rest == nil {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_unavailable", "MOD thumbnail is unavailable."))
	}

	thumbBytes, err := l.state.Rest.GetModThumbnail(modID)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", lang.LocalizeKey("profile.icon.mod_thumbnail_load_failed", "Failed to load MOD thumbnail."), err)
	}
	if len(thumbBytes) == 0 {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_unavailable", "MOD thumbnail is unavailable."))
	}

	decoded, _, err := image.Decode(bytes.NewReader(thumbBytes))
	if err != nil {
		return nil, errors.New(lang.LocalizeKey("profile.icon.mod_thumbnail_invalid", "MOD thumbnail is not a valid image."))
	}
	decoded = centerCropSquare(decoded)

	l.modThumbMu.Lock()
	l.modThumbnailImageCache[modID] = decoded
	l.modThumbnailFetched[modID] = true
	l.modThumbMu.Unlock()

	return encodeSquarePNG(decoded)
}

func placeholderProfileIcon(size int) image.Image {
	return image.NewPaletted(image.Rect(0, 0, size, size), color.Palette{theme.Color(theme.ColorNameInputBorder)})
}

func centerCropSquare(src image.Image) image.Image {
	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()
	if width <= 0 || height <= 0 {
		return placeholderProfileIcon(1)
	}

	side := min(width, height)
	startX := bounds.Min.X + (width-side)/2
	startY := bounds.Min.Y + (height-side)/2
	dstRect := image.Rect(0, 0, side, side)
	dst := image.NewRGBA(dstRect)
	imagedraw.Draw(dst, dstRect, src, image.Point{X: startX, Y: startY}, imagedraw.Src)
	return dst
}

func encodeSquarePNG(src image.Image) ([]byte, error) {
	cropped := centerCropSquare(src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, cropped); err != nil {
		return nil, fmt.Errorf("failed to encode profile icon: %w", err)
	}
	return buf.Bytes(), nil
}

func (l *Launcher) invalidateProfileIconCache(id uuid.UUID) {
	l.profileIconMu.Lock()
	defer l.profileIconMu.Unlock()
	delete(l.profileIconCache, id)
	delete(l.profileIconFetched, id)
}

func (l *Launcher) profileSquareIconImage(prof profile.Profile, fallbackSize int) image.Image {
	if prof.ID == uuid.Nil() {
		return placeholderProfileIcon(fallbackSize)
	}

	l.profileIconMu.Lock()
	if img, ok := l.profileIconCache[prof.ID]; ok {
		l.profileIconMu.Unlock()
		return img
	}
	l.profileIconMu.Unlock()

	iconPNG, err := l.state.ProfileManager.LoadIconPNG(prof.ID)
	if err != nil {
		slog.Warn("Failed to load profile icon image", "profileID", prof.ID.String(), "error", err)
		return placeholderProfileIcon(fallbackSize)
	}

	img := l.squareIconImageFromPNG(iconPNG, fallbackSize, prof.ID)

	l.profileIconMu.Lock()
	l.profileIconCache[prof.ID] = img
	l.profileIconFetched[prof.ID] = true
	l.profileIconMu.Unlock()

	return img
}

func (l *Launcher) squareIconImageFromPNG(iconPNG []byte, fallbackSize int, profileID uuid.UUID) image.Image {
	if len(iconPNG) == 0 {
		return placeholderProfileIcon(fallbackSize)
	}
	decoded, _, err := image.Decode(bytes.NewReader(iconPNG))
	if err != nil {
		slog.Warn("Failed to decode profile icon image", "profileID", profileID.String(), "error", err)
		return placeholderProfileIcon(fallbackSize)
	}
	return centerCropSquare(decoded)
}

func (l *Launcher) newProfileIconCanvas(prof profile.Profile, size float32, cornerRadius float32) *canvas.Image {
	img := canvas.NewImageFromImage(l.profileSquareIconImage(prof, int(size)))
	img.CornerRadius = cornerRadius
	img.SetMinSize(fyne.NewSquareSize(size))
	img.FillMode = canvas.ImageFillContain
	return img
}

func (l *Launcher) newProfileIconCanvasFromPNG(iconPNG []byte, size float32, cornerRadius float32) *canvas.Image {
	img := canvas.NewImageFromImage(l.squareIconImageFromPNG(iconPNG, int(size), uuid.Nil()))
	img.CornerRadius = cornerRadius
	img.SetMinSize(fyne.NewSquareSize(size))
	img.FillMode = canvas.ImageFillContain
	return img
}

func (l *Launcher) refreshProfileIconCanvas(target *canvas.Image, prof profile.Profile, fallbackSize int) {
	target.Image = l.profileSquareIconImage(prof, fallbackSize)
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

func (l *Launcher) refreshProfileIconCanvasFromPNG(target *canvas.Image, iconPNG []byte, fallbackSize int) {
	target.Image = l.squareIconImageFromPNG(iconPNG, fallbackSize, uuid.Nil())
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

func placeholderModThumbnail(size int) image.Image {
	return image.NewPaletted(image.Rect(0, 0, max(size, 1), max(size, 1)), color.Palette{theme.Color(theme.ColorNameInputBorder)})
}

func (l *Launcher) modThumbnailImage(modID string, fallbackSize int) image.Image {
	l.modThumbMu.Lock()
	img := l.modThumbnailImageCache[modID]
	l.modThumbMu.Unlock()
	if img == nil {
		return placeholderModThumbnail(fallbackSize)
	}
	return img
}

func (l *Launcher) newModThumbnailCanvas(modID string, size float32, cornerRadius float32) *canvas.Image {
	img := canvas.NewImageFromImage(l.modThumbnailImage(modID, int(size)))
	img.CornerRadius = cornerRadius
	img.SetMinSize(fyne.NewSquareSize(size))
	img.FillMode = canvas.ImageFillContain
	return img
}

func (l *Launcher) refreshModThumbnailCanvas(target *canvas.Image, modID string, fallbackSize int) {
	target.Image = l.modThumbnailImage(modID, fallbackSize)
	target.SetMinSize(fyne.NewSquareSize(float32(fallbackSize)))
	target.Refresh()
}

func (l *Launcher) ensureModThumbnailLoaded(modID string, onLoaded func()) {
	if modID == "" || l.state.Rest == nil {
		return
	}
	l.modThumbMu.Lock()
	if l.modThumbnailFetched[modID] || l.modThumbnailLoading[modID] {
		l.modThumbMu.Unlock()
		return
	}
	l.modThumbnailLoading[modID] = true
	l.modThumbMu.Unlock()

	go func(targetModID string) {
		thumbBytes, err := l.state.Rest.GetModThumbnail(targetModID)
		var decoded image.Image
		if err == nil && len(thumbBytes) > 0 {
			decoded, _, err = image.Decode(bytes.NewReader(thumbBytes))
			if err == nil {
				decoded = centerCropSquare(decoded)
			}
		}
		if err != nil {
			slog.Debug("Failed to load mod thumbnail", "modID", targetModID, "error", err)
		}

		l.modThumbMu.Lock()
		delete(l.modThumbnailLoading, targetModID)
		l.modThumbnailFetched[targetModID] = true
		if decoded != nil {
			l.modThumbnailImageCache[targetModID] = decoded
		}
		l.modThumbMu.Unlock()

		if onLoaded != nil {
			fyne.Do(onLoaded)
		}
	}(modID)
}
