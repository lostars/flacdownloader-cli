package ui

const scrolloff = 2

// uiLayout captures full-viewport proportional geometry (Yazi-style ratio layout).
// There is no fixed maximum content width; instead, wide terminals split into a
// left list pane and right local metadata preview pane while narrow/short screens
// collapse cleanly to a single full-width pane.
type uiLayout struct {
	width      int
	height     int
	padX       int
	innerWidth int
	split      bool
	compact    bool
	leftWidth  int
	rightWidth int
}

const paneDividerWidth = 3 // " │ "

func computeLayout(w, h int) uiLayout {
	w, h = max(1, w), max(1, h)
	padX := 0
	if w >= 30 {
		padX = 1
	}
	inner := max(1, w-2*padX)
	l := uiLayout{
		width:      w,
		height:     h,
		padX:       padX,
		innerWidth: inner,
		leftWidth:  inner,
		compact:    h < 14,
	}
	if w >= 120 && h >= 14 {
		l.split = true
		if w >= 170 {
			l.leftWidth = (inner * 58) / 100
		} else {
			l.leftWidth = (inner * 62) / 100
		}
		l.rightWidth = max(24, inner-l.leftWidth-paneDividerWidth)
		l.leftWidth = max(1, inner-l.rightWidth-paneDividerWidth)
	}
	return l
}

// scrollWindow computes a smooth scroll offset that preserves scrolloff lines of
// context above and below the cursor whenever list length allows.
func scrollWindow(cursor, total, rows, prev int) int {
	if rows <= 0 || total <= rows {
		return 0
	}
	maxOff := total - rows
	off := min(max(prev, 0), maxOff)
	margin := min(scrolloff, max(0, (rows-1)/2))
	if cursor < off+margin {
		off = max(0, cursor-margin)
	}
	if cursor >= off+rows-margin {
		off = min(maxOff, cursor-rows+1+margin)
	}
	return off
}
