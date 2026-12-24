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

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/iterm2"

	"flacdownloader/internal/i18n"
)

type coverMode uint8

const (
	coverNone coverMode = iota
	coverUnsupported
	coverSixel
	coverITerm2
	coverKitty
)

func (m coverMode) supportsImage() bool {
	return m == coverKitty || m == coverITerm2 || m == coverSixel
}

func (m coverMode) isRawOverlay() bool {
	return m == coverITerm2 || m == coverSixel
}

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
	return detectCoverModeEnv(func(k string) (string, bool) {
		if k == "NO_COLOR" {
			return "", false
		}
		return os.LookupEnv(k)
	})
}

func isKittyTerminalVersion(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "ghostty") || strings.Contains(lower, "kitty")
}

func isITerm2TerminalVersion(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(lower, "iterm2") || strings.Contains(lower, "wezterm")
}

func isTermuxEnv(lookup func(string) (string, bool)) bool {
	if v, ok := lookup("TERMUX_VERSION"); ok && v != "" {
		return true
	}
	if v, ok := lookup("PREFIX"); ok && strings.Contains(strings.ToLower(v), "com.termux") {
		return true
	}
	return false
}

func hasSixelAttribute(attrs []int) bool {
	for _, attr := range attrs {
		if attr == 4 {
			return true
		}
	}
	return false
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
	envMode := detectCoverMode(m.theme)
	if envMode == coverNone || envMode == coverKitty {
		return envMode
	}
	if os.Getenv("TMUX") == "" {
		if m.cover.kittyDetected {
			return coverKitty
		}
		if envMode == coverITerm2 || m.cover.iterm2Detected {
			return coverITerm2
		}
		if m.cover.sixelDetected {
			if isTermuxEnv(os.LookupEnv) {
				return coverITerm2
			}
			if _, _, ok := cellPixelsFunc(); ok {
				return coverSixel
			}
		}
	}
	return coverUnsupported
}

func detectCoverModeEnv(lookup func(string) (string, bool)) coverMode {
	if v, ok := lookup("NO_COLOR"); ok && v != "" {
		return coverNone
	}
	get := func(k string) string {
		v, _ := lookup(k)
		return v
	}
	// Inside tmux, graphics passthrough is off by default; treat as unsupported unless bypassed.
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
		if get("ITERM_SESSION_ID") != "" ||
			strings.Contains(termProg, "iterm") ||
			get("WEZTERM_EXECUTABLE") != "" ||
			strings.Contains(termProg, "wezterm") {
			return coverITerm2
		}
	}
	return coverUnsupported
}

// coverBox computes aspect-correct (cols, rows) inside the right preview pane.
// Returns (0, 0) when the pane is too small to display cover art comfortably.
func coverBox(rightW, rightH, imgW, imgH int, aspect float64) (int, int) {
	return coverBoxFor(rightW, rightH, imgW, imgH, aspect, false)
}

// coverBoxFor computes aspect-correct (cols, rows) for either the split right
// preview pane (dedicated == false) or the full-screen detailPage (dedicated == true).
func coverBoxFor(rightW, rightH, imgW, imgH int, aspect float64, dedicated bool) (int, int) {
	minH := 14
	if dedicated {
		minH = 12
	}
	if rightW < 18 || rightH < minH || imgW <= 0 || imgH <= 0 {
		return 0, 0
	}
	if aspect <= 0 {
		aspect = 2.0
	}
	maxRows := min(10, max(4, (rightH-6)/2))
	maxCols := min(28, rightW)
	if dedicated {
		maxRows = min(14, max(4, rightH-9))
		maxCols = min(44, rightW)
	}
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
		return resizeRGBA4(img.Pix, img.Stride, sb, dstW, dstH)
	case *image.NRGBA:
		return resizeNRGBA4(img.Pix, img.Stride, sb, dstW, dstH)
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

func resizeRGBA4(pix []byte, stride int, sb image.Rectangle, dstW, dstH int) *image.RGBA {
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := range dstH {
		sy0 := sb.Min.Y + (y*sh)/dstH
		sy1 := min(sb.Max.Y, max(sy0+1, sb.Min.Y+((y+1)*sh)/dstH))
		for x := range dstW {
			sx0 := sb.Min.X + (x*sw)/dstW
			sx1 := min(sb.Max.X, max(sx0+1, sb.Min.X+((x+1)*sw)/dstW))
			var rSum, gSum, bSum, count uint64
			for sy := sy0; sy < sy1; sy++ {
				rowOff := (sy-sb.Min.Y)*stride + (sx0-sb.Min.X)*4
				for sx := sx0; sx < sx1; sx++ {
					rSum += uint64(pix[rowOff])
					gSum += uint64(pix[rowOff+1])
					bSum += uint64(pix[rowOff+2])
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

func resizeNRGBA4(pix []byte, stride int, sb image.Rectangle, dstW, dstH int) *image.RGBA {
	sw, sh := sb.Dx(), sb.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := range dstH {
		sy0 := sb.Min.Y + (y*sh)/dstH
		sy1 := min(sb.Max.Y, max(sy0+1, sb.Min.Y+((y+1)*sh)/dstH))
		for x := range dstW {
			sx0 := sb.Min.X + (x*sw)/dstW
			sx1 := min(sb.Max.X, max(sx0+1, sb.Min.X+((x+1)*sw)/dstW))
			var rSum, gSum, bSum, aSum, count uint64
			for sy := sy0; sy < sy1; sy++ {
				rowOff := (sy-sb.Min.Y)*stride + (sx0-sb.Min.X)*4
				for sx := sx0; sx < sx1; sx++ {
					a := uint64(pix[rowOff+3])
					rSum += uint64(pix[rowOff]) * a
					gSum += uint64(pix[rowOff+1]) * a
					bSum += uint64(pix[rowOff+2]) * a
					aSum += a
					rowOff += 4
					count++
				}
			}
			if count > 0 {
				off := dst.PixOffset(x, y)
				denom := count * 255
				dst.Pix[off] = uint8((rSum + denom/2) / denom)
				dst.Pix[off+1] = uint8((gSum + denom/2) / denom)
				dst.Pix[off+2] = uint8((bSum + denom/2) / denom)
				dst.Pix[off+3] = uint8((aSum + count/2) / count)
			}
		}
	}
	return dst
}

func coverUnsupportedLines(width int, th theme) []string {
	notice := i18n.T(
		"Cover preview is not supported in this terminal",
		"当前终端不支持封面图片预览",
	)
	wrapped := wrapPlain(notice, width)
	if len(wrapped) > 2 {
		wrapped = wrapped[:2]
		wrapped[1] = ansi.Truncate(wrapped[1], width, "…")
	}
	lines := make([]string, len(wrapped))
	for i, line := range wrapped {
		lines[i] = th.mutedText(line)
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

// encodeKittyPNG downscales img to a crisp <=256px PNG with default compression
// to keep Kitty/iTerm2 Graphics Protocol PTY/SSH transmission fast and compact.
func encodeKittyPNG(img image.Image) ([]byte, error) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	const maxDim = 256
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

// iterm2EncodeSeq builds an OSC 1337 inline image sequence sized to cols x rows cells.
func iterm2EncodeSeq(cols, rows int, pngData []byte) string {
	if cols <= 0 || rows <= 0 || len(pngData) == 0 {
		return ""
	}
	encoded := make([]byte, base64.StdEncoding.EncodedLen(len(pngData)))
	base64.StdEncoding.Encode(encoded, pngData)
	return ansi.ITerm2(iterm2.File{
		Size:    int64(len(pngData)),
		Width:   iterm2.Cells(cols),
		Height:  iterm2.Cells(rows),
		Inline:  true,
		Content: encoded,
	})
}

const maxSixelDim = 480

func sixelTargetPixels(cols, rows, imgW, imgH int, cellW, cellH float64) (int, int) {
	if cols <= 0 || rows <= 0 || imgW <= 0 || imgH <= 0 || cellW <= 0 || cellH <= 0 {
		return 0, 0
	}
	boxW := float64(cols) * cellW
	boxH := float64(rows) * cellH
	scale := min(boxW/float64(imgW), boxH/float64(imgH))
	if scale <= 0 {
		return 0, 0
	}
	w := int(math.Floor(float64(imgW) * scale))
	h := int(math.Floor(float64(imgH) * scale))
	if w > maxSixelDim || h > maxSixelDim {
		capScale := min(float64(maxSixelDim)/float64(w), float64(maxSixelDim)/float64(h))
		w = int(math.Floor(float64(w) * capScale))
		h = int(math.Floor(float64(h) * capScale))
	}
	return max(1, w), max(1, h)
}

// encodeSixelSeq resizes img to fit strictly inside cols x rows terminal cells
// (given per-cell pixel dimensions) and encodes it as a DCS Sixel sequence.
func encodeSixelSeq(img image.Image, cols, rows int, cellW, cellH float64) string {
	if img == nil {
		return ""
	}
	b := img.Bounds()
	pxW, pxH := sixelTargetPixels(cols, rows, b.Dx(), b.Dy(), cellW, cellH)
	if pxW <= 0 || pxH <= 0 {
		return ""
	}
	scaled := resizeBox(img, pxW, pxH)
	return encodeRGBAAsSixel(scaled)
}

func rawOverlayPaintSeq(row, col int, payload string) string {
	if row <= 0 || col <= 0 || payload == "" {
		return ""
	}
	return ansi.SaveCursor + ansi.CursorPosition(col, row) + payload + ansi.RestoreCursor
}

func rawOverlayClearSeq(row, col, cols, rows int) string {
	if row <= 0 || col <= 0 || cols <= 0 || rows <= 0 {
		return ""
	}
	spaces := strings.Repeat(" ", cols)
	var b strings.Builder
	b.WriteString(ansi.SaveCursor)
	b.WriteString(ansiReset)
	for r := range rows {
		b.WriteString(ansi.CursorPosition(col, row+r))
		b.WriteString(spaces)
	}
	b.WriteString(ansi.RestoreCursor)
	return b.String()
}

func blankCoverLines(cols, rows int) []string {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	blank := strings.Repeat(" ", cols)
	lines := make([]string, rows)
	for i := range lines {
		lines[i] = blank
	}
	return lines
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
	if target == "" {
		return nil
	}
	mode := m.coverMode()
	if mode == coverUnsupported {
		if width < 12 || height < 6 {
			return nil
		}
		return coverUnsupportedLines(width, m.theme)
	}
	if m.cover.img == nil || m.cover.url != target {
		return nil
	}
	switch mode {
	case coverKitty:
		if m.cover.kittyID == 0 || m.cover.kittyURL != target || m.cover.kittyCols > width || m.cover.kittyRows+4 > height {
			return nil
		}
		return kittyPlaceholderLines(m.cover.kittyID, m.cover.kittyCols, m.cover.kittyRows)
	case coverITerm2, coverSixel:
		if m.cover.rawURL != target || m.cover.rawMode != mode || m.cover.rawPayload == "" {
			return nil
		}
		cols, rows := m.cover.rawRect.cols, m.cover.rawRect.rows
		if cols <= 0 || rows <= 0 || cols > width || rows+4 > height {
			return nil
		}
		return blankCoverLines(cols, rows)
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
	case coverITerm2:
		modeName = "iterm2"
	case coverSixel:
		modeName = "sixel"
	case coverUnsupported:
		return "unsupported"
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
	case coverITerm2, coverSixel:
		if m.cover.rawURL == target && m.cover.rawMode == mode && m.cover.rawPayload != "" {
			state := "pending"
			if m.cover.rawPainted {
				state = "painted"
			}
			return fmt.Sprintf("%s %dx%d @%d,%d %s (%dx%d)", modeName, m.cover.rawRect.cols, m.cover.rawRect.rows, m.cover.rawRect.row, m.cover.rawRect.col, state, width, height)
		}
		if m.cover.pendingRawURL == target || m.cover.pendingEncodeURL == target {
			return modeName + " · encoding"
		}
		return fmt.Sprintf("%s hidden (%dx%d)", modeName, width, height)
	default:
		return "disabled"
	}
}
