package main

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-sixel"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Pictures in the terminal: where the terminal draws Sixel (foot, WezTerm,
// iTerm2), profile pictures are drawn round at full resolution; elsewhere
// a monogram stands in.
//
// Bubble Tea rewrites only the lines that changed, and text written over a
// Sixel picture erases it, so a picture is attached to the end of the last
// line it covers (save the cursor, jump, draw, restore), and that line
// carries a marker made from every line under the picture: when any of
// them changes, the last line changes too and the picture is drawn again.

type pictures struct {
	ok           bool
	cellW, cellH int
	mu           sync.Mutex
	cache        map[string]string // path@size -> sixel
}

func newPictures() *pictures {
	p := &pictures{cache: map[string]string{}}
	switch os.Getenv("MSGTUI_SIXEL") {
	case "0":
		return p
	case "1":
		p.ok = true
	default:
		p.ok = strings.HasPrefix(os.Getenv("TERM"), "foot") || probeSixel()
	}
	if p.ok {
		ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
		if err != nil || ws.Xpixel == 0 || ws.Col == 0 {
			p.ok = false
			return p
		}
		p.cellW, p.cellH = int(ws.Xpixel)/int(ws.Col), int(ws.Ypixel)/int(ws.Row)
	}
	return p
}

// resize keeps the cell size right after the window changes.
func (p *pictures) resize() {
	if !p.ok {
		return
	}
	if ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ); err == nil && ws.Col > 0 && ws.Row > 0 {
		p.cellW, p.cellH = int(ws.Xpixel)/int(ws.Col), int(ws.Ypixel)/int(ws.Row)
	}
}

// probeSixel asks the terminal what it can do (DA1); 4 means Sixel.
func probeSixel() bool {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if !term.IsTerminal(in) || !term.IsTerminal(out) {
		return false
	}
	old, err := term.MakeRaw(in)
	if err != nil {
		return false
	}
	defer term.Restore(in, old)
	if _, err := os.Stdout.WriteString("\x1b[c"); err != nil {
		return false
	}
	var reply []byte
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		fds := []unix.PollFd{{Fd: int32(in), Events: unix.POLLIN}}
		if n, err := unix.Poll(fds, int(time.Until(deadline).Milliseconds())+1); n <= 0 || err != nil {
			break
		}
		buf := make([]byte, 128)
		n, err := unix.Read(in, buf)
		if n <= 0 || err != nil {
			break
		}
		reply = append(reply, buf[:n]...)
		if i := bytes.Index(reply, []byte("\x1b[?")); i >= 0 {
			if j := bytes.IndexByte(reply[i:], 'c'); j > 0 {
				for _, f := range strings.Split(string(reply[i+3:i+j]), ";") {
					if f == "4" {
						return true
					}
				}
				return false
			}
		}
	}
	return false
}

// sixelOf is a picture file as a round Sixel image of cols x rows cells
// (a photo: its own shape, filling the cells).
func (p *pictures) sixelOf(path string, cols, rows int, rect bool) string {
	side := min(cols*p.cellW, rows*p.cellH)
	side -= side % 6
	if side < 12 {
		return ""
	}
	key := fmt.Sprintf("%s@%d/%v", path, side, rect)
	p.mu.Lock()
	if s, ok := p.cache[key]; ok {
		p.mu.Unlock()
		return s
	}
	p.mu.Unlock()
	s := ""
	if f, err := os.Open(path); err == nil {
		if img, _, err := image.Decode(f); err == nil {
			if rect {
				pw, ph := cols*p.cellW, rows*p.cellH
				ph -= ph % 6
				s = encodeRect(img, pw, ph)
			} else {
				s = encodeRound(img, side)
			}
		}
		f.Close()
	}
	p.mu.Lock()
	p.cache[key] = s
	p.mu.Unlock()
	return s
}

// encodeRound scales the picture into a circle; the corners stay
// transparent, so the window shows through.
func encodeRound(img image.Image, side int) string {
	// the middle square of the picture
	b := img.Bounds()
	sq := min(b.Dx(), b.Dy())
	src := image.Rect(b.Min.X+(b.Dx()-sq)/2, b.Min.Y+(b.Dy()-sq)/2, 0, 0)
	src.Max = src.Min.Add(image.Pt(sq, sq))
	dst := image.NewNRGBA(image.Rect(0, 0, side, side))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, src, xdraw.Src, nil)
	r := float64(side) / 2
	for y := 0; y < side; y++ {
		for x := 0; x < side; x++ {
			dx, dy := float64(x)+0.5-r, float64(y)+0.5-r
			if dx*dx+dy*dy > r*r {
				dst.SetNRGBA(x, y, color.NRGBA{})
			}
		}
	}
	var buf bytes.Buffer
	enc := sixel.NewEncoder(&buf)
	enc.Transparent = true
	enc.Dither = true
	if err := enc.Encode(dst); err != nil {
		return ""
	}
	return strings.TrimRight(buf.String(), "\n")
}

// placed is a picture to draw at a place of the window.
type placed struct {
	x, y, cols, rows int
	path             string
	rect             bool // a photo: as it is, rounded corners only
}

// overlay draws the pictures on the frame (see the top of the file).
func (p *pictures) overlay(frame string, pics []placed) string {
	if !p.ok || len(pics) == 0 {
		return frame
	}
	lines := strings.Split(frame, "\n")
	for _, pic := range pics {
		data := p.sixelOf(pic.path, pic.cols, pic.rows, pic.rect)
		last := pic.y + pic.rows - 1
		if data == "" || pic.y < 0 || last >= len(lines) {
			continue
		}
		h := fnv.New32a()
		for _, l := range lines[pic.y : last+1] {
			h.Write([]byte(l))
		}
		marker := fmt.Sprintf("\x1b[%dC", h.Sum32()%97+1) // undone by the restore
		lines[last] += "\x1b7" + fmt.Sprintf("\x1b[%d;%dH", pic.y+1, pic.x+1) + data + marker + "\x1b8"
	}
	return strings.Join(lines, "\n")
}

// encodeRect fits a photo into pw x ph pixels (keeping its shape, centred)
// with softly rounded corners.
func encodeRect(img image.Image, pw, ph int) string {
	b := img.Bounds()
	if b.Dx() == 0 || b.Dy() == 0 || pw < 12 || ph < 12 {
		return ""
	}
	w, h := pw, pw*b.Dy()/b.Dx()
	if h > ph {
		h, w = ph, ph*b.Dx()/b.Dy()
	}
	h -= h % 6
	if w < 6 || h < 6 {
		return ""
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, b, xdraw.Src, nil)
	rad := float64(min(w, h)) / 10
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			cx, cy := -1.0, -1.0
			switch {
			case float64(x) < rad && float64(y) < rad:
				cx, cy = rad, rad
			case float64(x) >= float64(w)-rad && float64(y) < rad:
				cx, cy = float64(w)-rad, rad
			case float64(x) < rad && float64(y) >= float64(h)-rad:
				cx, cy = rad, float64(h)-rad
			case float64(x) >= float64(w)-rad && float64(y) >= float64(h)-rad:
				cx, cy = float64(w)-rad, float64(h)-rad
			}
			if cx >= 0 {
				dx, dy := float64(x)+0.5-cx, float64(y)+0.5-cy
				if dx*dx+dy*dy > rad*rad {
					dst.SetNRGBA(x, y, color.NRGBA{})
				}
			}
		}
	}
	var buf bytes.Buffer
	enc := sixel.NewEncoder(&buf)
	enc.Transparent = true
	enc.Dither = true
	if err := enc.Encode(dst); err != nil {
		return ""
	}
	return strings.TrimRight(buf.String(), "\n")
}
