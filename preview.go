package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"gitlab.com/koushamad/msgtui/core"
)

// previewOf is the picture a message shows in its bubble: the photo when
// it is downloaded, else the small preview the service sent along; ""
// when there is none or the terminal cannot draw pictures. With the
// pictures setting off, only a photo you downloaded is shown. rows and cols
// are its size in cells.
func (m *model) previewOf(x core.Message, bw int) (path string, rows, cols int) {
	if !m.pics.ok || x.Media == nil || x.Deleted {
		return "", 0, 0
	}
	switch x.Kind {
	case core.Photo, core.Video, core.Sticker:
	default:
		return "", 0, 0
	}
	if x.Media.Local != "" && strings.HasPrefix(x.Media.Mime, "image/") {
		if _, err := os.Stat(x.Media.Local); err == nil {
			path = x.Media.Local
		}
	}
	thumb := core.StrippedJPEG(x.Media.Thumb) // Telegram's come without their header
	if path == "" && m.cfg.Pictures && len(thumb) > 100 && thumb[0] == 0xFF && thumb[1] == 0xD8 {
		path = filepath.Join(dataDir(), "thumbs", string(x.Service)+"-"+safeName(x.ID)+".jpg")
		if _, err := os.Stat(path); err != nil {
			_ = os.MkdirAll(filepath.Dir(path), 0o700)
			if os.WriteFile(path, thumb, 0o600) != nil {
				return "", 0, 0
			}
		}
	}
	if path == "" {
		return "", 0, 0
	}
	cols = min(bw-4, 36)
	rows = 9
	if x.Media.Width > 0 && x.Media.Height > 0 && m.pics.cellH > 0 {
		// the photo's shape decides the height, within reason
		rows = cols * m.pics.cellW * x.Media.Height / x.Media.Width / m.pics.cellH
		rows = min(max(rows, 4), 14)
	}
	return path, rows, cols
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '_'
	}, s)
}

// linkHost is a link's site, for a preview that names none.
func linkHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}
