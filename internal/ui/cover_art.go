package ui

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"math"
	"net/url"
	"os"
	"strings"
	"sync"
)

type coverMode uint8

const (
	coverNone coverMode = iota
	coverHalfBlock
	coverKitty
)

// First 64 official Kitty Unicode placeholder row/column diacritics
// (from kitty's gen/rowcolumn-diacritics.txt).
var kittyDiacritics = [64]rune{
	0x0305, 0x030D, 0x030E, 0x0310, 0x0312, 0x033D, 0x033E, 0x033F,
	0x0346, 0x034A, 0x034B, 0x034C, 0x0350, 0x0351, 0x0352, 0x0357,
	0x035B, 0x0363, 0x0364, 0x0365, 0x0366, 0x0367, 0x0368, 0x0369,
	0x036A, 0x036B, 0x036C, 0x036D, 0x036E, 0x036F, 0x0483, 0x0484,
	0x0485, 0x0486, 0x0487, 0x0592, 0x0593, 0x0594, 0x0595, 0x0597,
	0x0598, 0x0599, 0x059C, 0x059D, 0x059E, 0x059F, 0x05A0, 0x05A1,
	0x05A8, 0x05A9, 0x05AB, 0x05AC, 0x05AF, 0x05C4, 0x0610, 0x0611,
	0x0612, 0x0613, 0x0614, 0x0615, 0x0616, 0x0617, 0x0657, 0x0658,
}

const kittyPlaceholderRune = '\U0010EEEE'

func detectCoverMode(th theme) coverMode {
	if th.noColor {
		return coverNone
	}
	return detectCoverModeEnv(os.LookupEnv)
}

func isKittyTerminalVersion(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "ghostty") || strings.Contains(lower, "kitty")
}

func isTrueColorTerminalVersion(name string) bool {
	if isKittyTerminalVersion(name) {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(name))
	for _, term := range []string{"wezterm", "iterm2", "foot", "alacritty", "konsole", "rio", "contour", "warp", "tabby", "mintty"} {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return false
}

func (m *Model) coverMode() coverMode {
	if m.theme.noColor {
		return coverNone
	}
	if mode := detectCoverMode(m.theme); mode != coverHalfBlock {
		return mode
	}
	if m.cover.kittyDetected && os.Getenv("TMUX") == "" {
		return coverKitty
	}
	return coverHalfBlock
}

func detectCoverModeEnv(lookup func(string) (string, bool)) coverMode {
	if v, ok := lookup("NO_COLOR"); ok && v != "" {
		return coverNone
	}
	get := func(k string) string {
		v, _ := lookup(k)
		return v
	}
	// Inside tmux, APC passthrough is off by default; fall back to half-block so covers always render.
	if get("TMUX") == "" {
		termProg := strings.ToLower(get("TERM_PROGRAM"))
		term := strings.ToLower(get("TERM"))
		if get("GHOSTTY_RESOURCES_DIR") != "" ||
			strings.Contains(termProg, "ghostty") ||
			strings.Contains(term, "ghostty") ||
			get("KITTY_WINDOW_ID") != "" ||
			strings.Contains(term, "kitty") {
			return coverKitty
		}
	}
	return coverHalfBlock
}

// coverBox computes aspect-correct (cols, rows) inside the right preview pane.
// Returns (0, 0) when the pane is too small to display cover art comfortably.
func coverBox(rightW, rightH, imgW, imgH int, aspect float64) (int, int) {
	if rightW < 18 || rightH < 14 || imgW <= 0 || imgH <= 0 {
		return 0, 0
	}
	if aspect <= 0 {
		aspect = 2.0
	}
	maxRows := min(10, max(4, (rightH-6)/2))
	maxCols := min(28, rightW)
	imgRatio := float64(imgW) / float64(imgH)

	rows := maxRows
	cols := int(math.Round(float64(rows) * imgRatio * aspect))
	if cols > maxCols {
		cols = maxCols
		rows = int(math.Round(float64(cols) / (imgRatio * aspect)))
	}
	rows = min(max(rows, 2), min(maxRows, len(kittyDiacritics)))
	cols = min(max(cols, 4), min(maxCols, len(kittyDiacritics)))
	return cols, rows
}

func decodeCoverImage(data []byte) (image.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

// resizeBox downsamples src to dstW x dstH using area box averaging for clean,
// anti-aliased thumbnails with zero external dependencies.
func resizeBox(src image.Image, dstW, dstH int) *image.RGBA {
	if dstW <= 0 || dstH <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	if sw <= 0 || sh <= 0 {
		return dst
	}
	switch img := src.(type) {
	case *image.YCbCr:
		for y := range dstH {
			sy0 := sb.Min.Y + (y*sh)/dstH
			sy1 := min(sb.Max.Y, max(sy0+1, sb.Min.Y+((y+1)*sh)/dstH))
			for x := range dstW {
				sx0 := sb.Min.X + (x*sw)/dstW
				sx1 := min(sb.Max.X, max(sx0+1, sb.Min.X+((x+1)*sw)/dstW))
				var rSum, gSum, bSum, count uint64
				for sy := sy0; sy < sy1; sy++ {
					for sx := sx0; sx < sx1; sx++ {
						yi := img.YOffset(sx, sy)
						ci := img.COffset(sx, sy)
						r, g, b := color.YCbCrToRGB(img.Y[yi], img.Cb[ci], img.Cr[ci])
						rSum += uint64(r)
						gSum += uint64(g)
						bSum += uint64(b)
						count++
					}
				}
				if count > 0 {
					off := dst.PixOffset(x, y)
					dst.Pix[off] = uint8(rSum / count)
					dst.Pix[off+1] = uint8(gSum / count)
					dst.Pix[off+2] = uint8(bSum / count)
					dst.Pix[off+3] = 255
				}
			}
		}
		return dst
	case *image.RGBA:
		for y := range dstH {
			sy0 := sb.Min.Y + (y*sh)/dstH
			sy1 := min(sb.Max.Y, max(sy0+1, sb.Min.Y+((y+1)*sh)/dstH))
			for x := range dstW {
				sx0 := sb.Min.X + (x*sw)/dstW
				sx1 := min(sb.Max.X, max(sx0+1, sb.Min.X+((x+1)*sw)/dstW))
				var rSum, gSum, bSum, count uint64
				for sy := sy0; sy < sy1; sy++ {
					rowOff := img.PixOffset(sx0, sy)
					for sx := sx0; sx < sx1; sx++ {
						rSum += uint64(img.Pix[rowOff])
						gSum += uint64(img.Pix[rowOff+1])
						bSum += uint64(img.Pix[rowOff+2])
						rowOff += 4
						count++
					}
				}
				if count > 0 {
					off := dst.PixOffset(x, y)
					dst.Pix[off] = uint8(rSum / count)
					dst.Pix[off+1] = uint8(gSum / count)
					dst.Pix[off+2] = uint8(bSum / count)
					dst.Pix[off+3] = 255
				}
			}
		}
		return dst
	case *image.NRGBA:
		for y := range dstH {
			sy0 := sb.Min.Y + (y*sh)/dstH
			sy1 := min(sb.Max.Y, max(sy0+1, sb.Min.Y+((y+1)*sh)/dstH))
			for x := range dstW {
				sx0 := sb.Min.X + (x*sw)/dstW
				sx1 := min(sb.Max.X, max(sx0+1, sb.Min.X+((x+1)*sw)/dstW))
				var rSum, gSum, bSum, count uint64
				for sy := sy0; sy < sy1; sy++ {
					rowOff := img.PixOffset(sx0, sy)
					for sx := sx0; sx < sx1; sx++ {
						rSum += uint64(img.Pix[rowOff])
						gSum += uint64(img.Pix[rowOff+1])
						bSum += uint64(img.Pix[rowOff+2])
						rowOff += 4
						count++
					}
				}
				if count > 0 {
					off := dst.PixOffset(x, y)
					dst.Pix[off] = uint8(rSum / count)
					dst.Pix[off+1] = uint8(gSum / count)
					dst.Pix[off+2] = uint8(bSum / count)
					dst.Pix[off+3] = 255
				}
			}
		}
		return dst
	}
	for y := range dstH {
		sy0 := sb.Min.Y + (y*sh)/dstH
		sy1 := min(sb.Max.Y, max(sy0+1, sb.Min.Y+((y+1)*sh)/dstH))
		for x := range dstW {
			sx0 := sb.Min.X + (x*sw)/dstW
			sx1 := min(sb.Max.X, max(sx0+1, sb.Min.X+((x+1)*sw)/dstW))
			var rSum, gSum, bSum, count uint64
			for sy := sy0; sy < sy1; sy++ {
				for sx := sx0; sx < sx1; sx++ {
					r, g, b, _ := src.At(sx, sy).RGBA()
					rSum += uint64(r >> 8)
					gSum += uint64(g >> 8)
					bSum += uint64(b >> 8)
					count++
				}
			}
			if count > 0 {
				off := dst.PixOffset(x, y)
				dst.Pix[off] = uint8(rSum / count)
				dst.Pix[off+1] = uint8(gSum / count)
				dst.Pix[off+2] = uint8(bSum / count)
				dst.Pix[off+3] = 255
			}
		}
	}
	return dst
}

// renderHalfBlock renders img into cols x rows terminal cells using Unicode
// upper half-blocks (▀) with 24-bit TrueColor foreground/background pairs.
func renderHalfBlock(img image.Image, cols, rows int) []string {
	if img == nil || cols <= 0 || rows <= 0 {
		return nil
	}
	scaled := resizeBox(img, cols, rows*2)
	lines := make([]string, rows)
	for row := range rows {
		var b strings.Builder
		b.Grow(cols * 28)
		yTop := row * 2
		yBot := yTop + 1
		for col := range cols {
			tOff := scaled.PixOffset(col, yTop)
			bOff := scaled.PixOffset(col, yBot)
			fmt.Fprintf(&b, "\x1b[38;2;%d;%d;%d;48;2;%d;%d;%dm▀",
				scaled.Pix[tOff], scaled.Pix[tOff+1], scaled.Pix[tOff+2],
				scaled.Pix[bOff], scaled.Pix[bOff+1], scaled.Pix[bOff+2])
		}
		b.WriteString(ansiReset)
		lines[row] = b.String()
	}
	return lines
}

// previewCoverURLs returns preferred lightweight thumbnail URLs for fast terminal preview.
// Download-time embedding uses separate full-resolution URLs and is unaffected.
func previewCoverURLs(location string) []string {
	location = strings.TrimSpace(location)
	if location == "" {
		return nil
	}
	if strings.HasSuffix(location, "_org.jpg") {
		base := strings.TrimSuffix(location, "_org.jpg")
		return []string{base + "_300.jpg", base + "_600.jpg", location}
	}
	if strings.HasSuffix(location, "_600.jpg") {
		base := strings.TrimSuffix(location, "_600.jpg")
		return []string{base + "_300.jpg", location}
	}
	if u, err := url.Parse(location); err == nil && strings.EqualFold(u.Scheme, "https") && u.RawQuery == "" && u.Fragment == "" {
		host := strings.ToLower(u.Hostname())
		slash := strings.LastIndexByte(u.Path, '/')
		if slash >= 0 {
			prefix := u.Path[:slash+1]
			file := u.Path[slash+1:]
			switch host {
			case "resources.tidal.com":
				if strings.HasPrefix(u.Path, "/images/") && strings.HasSuffix(strings.ToLower(file), ".jpg") && file != "320x320.jpg" {
					copyURL := *u
					copyURL.Path = prefix + "320x320.jpg"
					copyURL.RawPath = ""
					return []string{copyURL.String(), location}
				}
			case "cdn-images.dzcdn.net", "e-cdns-images.dzcdn.net":
				if strings.HasPrefix(u.Path, "/images/cover/") {
					for _, sz := range []string{"1000x1000-", "500x500-"} {
						if rest, ok := strings.CutPrefix(file, sz); ok {
							copyURL := *u
							copyURL.Path = prefix + "250x250-" + rest
							copyURL.RawPath = ""
							return []string{copyURL.String(), location}
						}
					}
				}
			}
		}
	}
	return []string{location}
}

type previewArt struct {
	img     image.Image
	pngData []byte
}

type previewArtCache struct {
	mu          sync.Mutex
	maxEntries  int
	order       []string
	entries     map[string]previewArt
	prefetching map[string]struct{}
	prefetchSem chan struct{}
}

func newPreviewArtCache(maxEntries int) *previewArtCache {
	if maxEntries <= 0 {
		maxEntries = 64
	}
	return &previewArtCache{
		maxEntries:  maxEntries,
		entries:     make(map[string]previewArt, maxEntries),
		prefetching: make(map[string]struct{}),
		prefetchSem: make(chan struct{}, 2),
	}
}

func (c *previewArtCache) get(url string) (previewArt, bool) {
	if c == nil || url == "" {
		return previewArt{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	art, ok := c.entries[url]
	return art, ok
}

func (c *previewArtCache) has(url string) bool {
	_, ok := c.get(url)
	return ok
}

func (c *previewArtCache) put(url string, art previewArt) {
	if c == nil || url == "" || art.img == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if existing, ok := c.entries[url]; ok {
		if len(art.pngData) == 0 && len(existing.pngData) > 0 {
			art.pngData = existing.pngData
		}
		c.entries[url] = art
		return
	}
	for len(c.order) >= c.maxEntries {
		oldest := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, oldest)
	}
	c.order = append(c.order, url)
	c.entries[url] = art
}

func (c *previewArtCache) claimPrefetch(url string) bool {
	if c == nil || url == "" {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[url]; ok {
		return false
	}
	if _, ok := c.prefetching[url]; ok {
		return false
	}
	c.prefetching[url] = struct{}{}
	return true
}

func (c *previewArtCache) releasePrefetch(url string) {
	if c == nil || url == "" {
		return
	}
	c.mu.Lock()
	delete(c.prefetching, url)
	c.mu.Unlock()
}

// encodeKittyPNG downscales img to a crisp <=220px PNG with default compression
// to keep Kitty Graphics Protocol PTY/SSH transmission fast and compact.
func encodeKittyPNG(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	const maxDim = 220
	if w > maxDim || h > maxDim {
		if w >= h {
			h = max(1, (h*maxDim)/w)
			w = maxDim
		} else {
			w = max(1, (w*maxDim)/h)
			h = maxDim
		}
		img = resizeBox(img, w, h)
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.DefaultCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// kittyTransmitPNG builds Kitty Graphics Protocol sequences that transmit a PNG
// in 4096-byte base64 chunks (a=t,f=100,t=d) and then register a virtual placement
// (a=p,U=1) for image ID id (16..255) spanning cols x rows.
func kittyTransmitPNG(id uint8, cols, rows int, pngData []byte) string {
	if id == 0 || cols <= 0 || rows <= 0 || len(pngData) == 0 {
		return ""
	}
	encoded := base64.StdEncoding.EncodeToString(pngData)
	const chunkSize = 4096
	var out strings.Builder
	for off := 0; off < len(encoded); off += chunkSize {
		end := min(off+chunkSize, len(encoded))
		more := 0
		if end < len(encoded) {
			more = 1
		}
		if off == 0 {
			fmt.Fprintf(&out, "\x1b_Ga=t,f=100,t=d,i=%d,q=2,m=%d;%s\x1b\\",
				id, more, encoded[off:end])
		} else {
			fmt.Fprintf(&out, "\x1b_Gm=%d,q=2;%s\x1b\\", more, encoded[off:end])
		}
	}
	fmt.Fprintf(&out, "\x1b_Ga=p,U=1,i=%d,c=%d,r=%d,q=2\x1b\\", id, cols, rows)
	return out.String()
}

func kittyDelete(id uint8) string {
	if id == 0 {
		return ""
	}
	return fmt.Sprintf("\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", id)
}

// kittyPlaceholderLines builds the cols x rows Unicode placeholder grid (U+10EEEE
// with row/column diacritics and 256-color foreground encoding the image ID).
// Using 38;5;<id> with id in 16..255 preserves exact IDs across ultraviolet's
// TrueColor and ANSI256 color profiles.
func kittyPlaceholderLines(id uint8, cols, rows int) []string {
	if id == 0 || cols <= 0 || rows <= 0 || cols > len(kittyDiacritics) || rows > len(kittyDiacritics) {
		return nil
	}
	fg := fmt.Sprintf("\x1b[38;5;%dm", id)
	lines := make([]string, rows)
	for y := range rows {
		var b strings.Builder
		b.WriteString(fg)
		for x := range cols {
			b.WriteRune(kittyPlaceholderRune)
			b.WriteRune(kittyDiacritics[y])
			b.WriteRune(kittyDiacritics[x])
		}
		b.WriteString(ansiReset)
		lines[y] = b.String()
	}
	return lines
}

func (m *Model) activeCoverLines(width, height int) []string {
	target := m.activeCoverURL()
	if target == "" || m.cover.img == nil || m.cover.url != target {
		return nil
	}
	mode := m.coverMode()
	switch mode {
	case coverKitty:
		if m.cover.kittyID == 0 || m.cover.kittyURL != target || m.cover.kittyCols > width || m.cover.kittyRows+4 > height {
			return nil
		}
		return kittyPlaceholderLines(m.cover.kittyID, m.cover.kittyCols, m.cover.kittyRows)
	case coverHalfBlock:
		if len(m.cover.halfLines) == 0 || m.cover.halfCols > width || m.cover.halfRows+4 > height {
			return nil
		}
		return m.cover.halfLines
	default:
		return nil
	}
}

func (m *Model) coverDebugStatus(width, height int) string {
	mode := m.coverMode()
	modeName := "none"
	switch mode {
	case coverKitty:
		modeName = "kitty"
	case coverHalfBlock:
		modeName = "half"
	}
	target := m.activeCoverURL()
	if target == "" {
		return modeName + " · no url"
	}
	if m.cover.err != "" && m.cover.errURL == target {
		return modeName + " · err: " + m.cover.err
	}
	if m.cover.loadingURL == target {
		return modeName + " · loading"
	}
	if m.cover.img == nil || m.cover.url != target {
		return modeName + " · waiting"
	}
	switch mode {
	case coverKitty:
		if m.cover.kittyID != 0 {
			return fmt.Sprintf("kitty %dx%d id=%d (%dx%d)", m.cover.kittyCols, m.cover.kittyRows, m.cover.kittyID, width, height)
		}
		if m.cover.pendingKittyID != 0 {
			return fmt.Sprintf("kitty uploading id=%d", m.cover.pendingKittyID)
		}
		return fmt.Sprintf("kitty hidden (%dx%d)", width, height)
	case coverHalfBlock:
		return fmt.Sprintf("half %dx%d (%dx%d)", m.cover.halfCols, m.cover.halfRows, width, height)
	default:
		return "disabled"
	}
}
