//go:build windows

package ui

var cellPixelsFunc = terminalCellPixels

func terminalCellPixels() (float64, float64, bool) {
	return 0, 0, false
}

func terminalCellAspect() float64 {
	cellW, cellH, ok := cellPixelsFunc()
	if !ok {
		return 2.0
	}
	ratio := cellH / cellW
	if ratio < 1.0 || ratio > 4.0 {
		return 2.0
	}
	return ratio
}
