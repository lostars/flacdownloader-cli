package ui

import (
	"image"
	"sort"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

type rgbColor struct {
	r, g, b uint8
}

type colorBucket struct {
	r5, g5, b5 uint8
	key        uint16
	count      uint64
	rSum       uint64
	gSum       uint64
	bSum       uint64
}

type colorBox struct {
	buckets []colorBucket
	rMin    uint8
	rMax    uint8
	gMin    uint8
	gMax    uint8
	bMin    uint8
	bMax    uint8
	total   uint64
}

func makeColorBox(buckets []colorBucket) colorBox {
	b := colorBox{
		buckets: buckets,
		rMin:    31, gMin: 31, bMin: 31,
	}
	for _, entry := range buckets {
		if entry.r5 < b.rMin {
			b.rMin = entry.r5
		}
		if entry.r5 > b.rMax {
			b.rMax = entry.r5
		}
		if entry.g5 < b.gMin {
			b.gMin = entry.g5
		}
		if entry.g5 > b.gMax {
			b.gMax = entry.g5
		}
		if entry.b5 < b.bMin {
			b.bMin = entry.b5
		}
		if entry.b5 > b.bMax {
			b.bMax = entry.b5
		}
		b.total += entry.count
	}
	return b
}

func (b colorBox) longestAxis() (axis int, span uint8) {
	rSpan := b.rMax - b.rMin
	gSpan := b.gMax - b.gMin
	bSpan := b.bMax - b.bMin
	if rSpan >= gSpan && rSpan >= bSpan {
		return 0, rSpan
	}
	if gSpan >= bSpan {
		return 1, gSpan
	}
	return 2, bSpan
}

// quantizeMedianCut reduces img to at most maxColors adaptive RGB colors using
// a 5-bit RGB histogram + median cut, returning the palette and per-pixel indices.
func quantizeMedianCut(img *image.RGBA, maxColors int) ([]rgbColor, []uint8) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || maxColors <= 0 {
		return nil, nil
	}
	if maxColors > 256 {
		maxColors = 256
	}

	var hist [32768]colorBucket
	var keys []uint16
	for y := range h {
		rowOff := y * img.Stride
		for x := range w {
			off := rowOff + x*4
			r, g, bl := img.Pix[off], img.Pix[off+1], img.Pix[off+2]
			r5, g5, b5 := r>>3, g>>3, bl>>3
			key := uint16(r5)<<10 | uint16(g5)<<5 | uint16(b5)
			entry := &hist[key]
			if entry.count == 0 {
				entry.r5, entry.g5, entry.b5 = r5, g5, b5
				entry.key = key
				keys = append(keys, key)
			}
			entry.count++
			entry.rSum += uint64(r)
			entry.gSum += uint64(g)
			entry.bSum += uint64(bl)
		}
	}

	buckets := make([]colorBucket, len(keys))
	for i, key := range keys {
		buckets[i] = hist[key]
	}

	boxes := make([]colorBox, 1, min(maxColors, len(buckets)))
	boxes[0] = makeColorBox(buckets)

	for len(boxes) < maxColors {
		bestIdx := -1
		var bestScore uint64
		for i, box := range boxes {
			if len(box.buckets) < 2 {
				continue
			}
			_, span := box.longestAxis()
			if span == 0 {
				continue
			}
			score := uint64(span) * box.total
			if score > bestScore {
				bestScore = score
				bestIdx = i
			}
		}
		if bestIdx < 0 {
			break
		}

		box := boxes[bestIdx]
		axis, _ := box.longestAxis()
		sort.Slice(box.buckets, func(i, j int) bool {
			switch axis {
			case 0:
				return box.buckets[i].r5 < box.buckets[j].r5
			case 1:
				return box.buckets[i].g5 < box.buckets[j].g5
			default:
				return box.buckets[i].b5 < box.buckets[j].b5
			}
		})

		half := box.total / 2
		var acc uint64
		split := 1
		for i, entry := range box.buckets {
			acc += entry.count
			if acc >= half && i+1 < len(box.buckets) {
				split = i + 1
				break
			}
		}
		boxes[bestIdx] = makeColorBox(box.buckets[:split])
		boxes = append(boxes, makeColorBox(box.buckets[split:]))
	}

	palette := make([]rgbColor, len(boxes))
	var lut [32768]uint8
	for i, box := range boxes {
		var rSum, gSum, bSum, total uint64
		for _, entry := range box.buckets {
			rSum += entry.rSum
			gSum += entry.gSum
			bSum += entry.bSum
			total += entry.count
			lut[entry.key] = uint8(i)
		}
		if total > 0 {
			palette[i] = rgbColor{
				r: uint8((rSum + total/2) / total),
				g: uint8((gSum + total/2) / total),
				b: uint8((bSum + total/2) / total),
			}
		}
	}

	indices := make([]uint8, w*h)
	for y := range h {
		rowOff := y * img.Stride
		dstOff := y * w
		for x := range w {
			off := rowOff + x*4
			key := uint16(img.Pix[off]>>3)<<10 | uint16(img.Pix[off+1]>>3)<<5 | uint16(img.Pix[off+2]>>3)
			indices[dstOff+x] = lut[key]
		}
	}
	return palette, indices
}

// encodeRGBAAsSixel encodes an RGBA image into a complete DCS Sixel sequence
// using adaptive 256-color median-cut quantization and RLE compression.
func encodeRGBAAsSixel(img *image.RGBA) string {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return ""
	}
	palette, indices := quantizeMedianCut(img, 256)
	if len(palette) == 0 {
		return ""
	}

	var payload strings.Builder
	payload.Grow(len(palette)*18 + w*h/2)
	payload.WriteString(`"1;1;`)
	payload.WriteString(strconv.Itoa(w))
	payload.WriteByte(';')
	payload.WriteString(strconv.Itoa(h))

	for i, c := range palette {
		payload.WriteByte('#')
		payload.WriteString(strconv.Itoa(i))
		payload.WriteString(";2;")
		payload.WriteString(strconv.Itoa((int(c.r)*100 + 127) / 255))
		payload.WriteByte(';')
		payload.WriteString(strconv.Itoa((int(c.g)*100 + 127) / 255))
		payload.WriteByte(';')
		payload.WriteString(strconv.Itoa((int(c.b)*100 + 127) / 255))
	}

	var used [256]bool
	usedList := make([]uint8, 0, len(palette))
	bandMask := make([]byte, w)

	for bandY := 0; bandY < h; bandY += 6 {
		bandRows := min(6, h-bandY)
		usedList = usedList[:0]
		for dy := range bandRows {
			row := indices[(bandY+dy)*w : (bandY+dy+1)*w]
			for _, ci := range row {
				if !used[ci] {
					used[ci] = true
					usedList = append(usedList, ci)
				}
			}
		}

		for pass, ci := range usedList {
			if pass > 0 {
				payload.WriteByte('$')
			}
			clear(bandMask)
			lastNonZero := -1
			for dy := range bandRows {
				bit := byte(1 << dy)
				row := indices[(bandY+dy)*w : (bandY+dy+1)*w]
				for x, px := range row {
					if px == ci {
						bandMask[x] |= bit
						if x > lastNonZero {
							lastNonZero = x
						}
					}
				}
			}
			if lastNonZero < 0 {
				continue
			}
			payload.WriteByte('#')
			payload.WriteString(strconv.Itoa(int(ci)))
			writeSixelRLE(&payload, bandMask[:lastNonZero+1])
		}
		for _, ci := range usedList {
			used[ci] = false
		}
		if bandY+6 < h {
			payload.WriteByte('-')
		}
	}

	return ansi.SixelGraphics(0, 1, 0, []byte(payload.String()))
}

func writeSixelRLE(out *strings.Builder, masks []byte) {
	i := 0
	for i < len(masks) {
		m := masks[i]
		run := 1
		for i+run < len(masks) && masks[i+run] == m {
			run++
		}
		ch := byte('?') + m
		if run >= 4 {
			out.WriteByte('!')
			out.WriteString(strconv.Itoa(run))
			out.WriteByte(ch)
		} else {
			for range run {
				out.WriteByte(ch)
			}
		}
		i += run
	}
}
