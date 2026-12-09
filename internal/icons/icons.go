// Package icons draws deepin-lock's tray and window icons.
//
// They are painted in code so the app ships without image files and the
// icons follow the theme: a black-and-transparent template for the tray,
// grey when the monitor is paused, red when a bound device is away.
package icons

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
)

// Kind is which icon to draw.
type Kind int

const (
	// Active is a normal, unlocked-and-watching state.
	Active Kind = iota
	// Paused is monitoring disabled.
	Paused
	// Away is a bound device missing, or the screen locked by us.
	Away
)

// Tray returns a 32x32 PNG. It is a padlock: shut when away, open when
// active, and faded when paused.
func Tray(kind Kind) []byte {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	ink := color.NRGBA{0, 0, 0, 255}
	if kind == Paused {
		ink = color.NRGBA{0, 0, 0, 110}
	}

	// Shackle: an arc of a ring.
	cx, cy := size/2, 12
	for y := 3; y < 22; y++ {
		for x := 7; x < 25; x++ {
			dx, dy := x-cx, y-cy
			dist2 := dx*dx + dy*dy
			switch kind {
			case Away:
				// Closed: the full upper ring.
				if dist2 >= 7*7 && dist2 <= 9*9 && y <= cy+1 {
					img.Set(x, y, ink)
				}
			default:
				// Open: the ring with a gap on the right, as an unlocked
				// padlock.
				if dist2 >= 7*7 && dist2 <= 9*9 && y <= cy+1 && !(dx > 3 && y > cy-8) {
					img.Set(x, y, ink)
				}
			}
		}
	}

	// Body: a rounded rectangle.
	bodyTop, bodyBottom := 14, 28
	bodyLeft, bodyRight := 5, 27
	radius := 3
	for y := bodyTop; y < bodyBottom; y++ {
		for x := bodyLeft; x < bodyRight; x++ {
			if !insideRounded(x, y, bodyLeft, bodyTop, bodyRight, bodyBottom, radius) {
				continue
			}
			img.Set(x, y, ink)
		}
	}

	// Keyhole: cut it out of the body so the icon reads at 16px.
	for y := 18; y < 25; y++ {
		for x := 14; x < 18; x++ {
			if y >= 22 || (x >= 15 && x < 17) {
				img.Set(x, y, color.NRGBA{0, 0, 0, 0})
			}
		}
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func insideRounded(x, y, left, top, right, bottom, r int) bool {
	if x >= left+r && x < right-r {
		return true
	}
	if y >= top+r && y < bottom-r {
		return true
	}
	cx := left + r
	if x >= right-r {
		cx = right - r - 1
	}
	cy := top + r
	if y >= bottom-r {
		cy = bottom - r - 1
	}
	dx, dy := x-cx, y-cy
	return dx*dx+dy*dy <= r*r
}
