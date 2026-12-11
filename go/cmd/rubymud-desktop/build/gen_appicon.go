//go:build ignore

// gen_appicon renders build/appicon.png (1024x1024) from the geometry of the
// web app icon, ui/public/app-icon.svg: a dark rounded square with a green
// prompt chevron and a cyan cursor bar. The 512-unit SVG is drawn into the
// 824px body of Apple's 1024px app icon grid (100px transparent margin), so
// it sits in the Dock like other macOS icons. Replace appicon.png with any
// 1024x1024 PNG to change the icon; this generator is only the placeholder.
//
//	cd go/cmd/rubymud-desktop && go run build/gen_appicon.go
package main

import (
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
)

const (
	size    = 1024
	margin  = 100.0
	body    = size - 2*margin
	scale   = body / 512.0 // SVG viewBox is 512x512
	samples = 4            // supersampling per axis
)

type rgb struct{ r, g, b float64 }

var (
	background = rgb{0x15, 0x19, 0x1e}
	green      = rgb{0x9e, 0xce, 0x6a}
	cyan       = rgb{0x7d, 0xcf, 0xff}
)

type pt struct{ x, y float64 }

// segDist is the distance from p to segment ab.
func segDist(p, a, b pt) float64 {
	dx, dy := b.x-a.x, b.y-a.y
	t := ((p.x-a.x)*dx + (p.y-a.y)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(p.x-(a.x+t*dx), p.y-(a.y+t*dy))
}

// inRoundedRect reports whether p (SVG units) is inside the 512x512 rect with rx=128.
func inRoundedRect(p pt) bool {
	const w, r = 512.0, 128.0
	if p.x < 0 || p.y < 0 || p.x > w || p.y > w {
		return false
	}
	cx := math.Max(r, math.Min(w-r, p.x))
	cy := math.Max(r, math.Min(w-r, p.y))
	return math.Hypot(p.x-cx, p.y-cy) <= r
}

// shade returns the SVG paint at p, in drawing order, or ok=false for transparent.
func shade(p pt) (rgb, bool) {
	if !inRoundedRect(p) {
		return rgb{}, false
	}
	const half = 24.0 // stroke-width 48, round caps and joins
	chevron := segDist(p, pt{140, 164}, pt{256, 256}) <= half || segDist(p, pt{256, 256}, pt{140, 348}) <= half
	if segDist(p, pt{296, 352}, pt{404, 352}) <= half {
		return cyan, true
	}
	if chevron {
		return green, true
	}
	return background, true
}

func main() {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, covered float64
			for sy := 0; sy < samples; sy++ {
				for sx := 0; sx < samples; sx++ {
					px := (float64(x) + (float64(sx)+0.5)/samples - margin) / scale
					py := (float64(y) + (float64(sy)+0.5)/samples - margin) / scale
					if c, ok := shade(pt{px, py}); ok {
						r, g, b, covered = r+c.r, g+c.g, b+c.b, covered+1
					}
				}
			}
			if covered == 0 {
				continue
			}
			img.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Round(r / covered)),
				G: uint8(math.Round(g / covered)),
				B: uint8(math.Round(b / covered)),
				A: uint8(math.Round(255 * covered / (samples * samples))),
			})
		}
	}
	out, err := os.Create("build/appicon.png")
	if err != nil {
		log.Fatal(err)
	}
	defer out.Close()
	if err := png.Encode(out, img); err != nil {
		log.Fatal(err)
	}
}
