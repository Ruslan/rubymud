// Command pngicon writes a square PNG icon of the given size from
// build/appicon.png, for the Linux package (scripts/build_desktop_linux):
// desktop icon themes expect the standard sizes, not the 1024px original.
//
//	go run ./build/pngicon -size 256 -out rubymud.png
package main

import (
	"flag"
	"image"
	"image/png"
	"log"
	"os"

	"golang.org/x/image/draw"
)

func main() {
	src := flag.String("in", "build/appicon.png", "source PNG")
	size := flag.Int("size", 256, "output width and height in pixels")
	out := flag.String("out", "", "output PNG (required)")
	flag.Parse()
	if *out == "" || *size < 1 {
		flag.Usage()
		os.Exit(2)
	}

	f, err := os.Open(*src)
	if err != nil {
		log.Fatal(err)
	}
	img, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		log.Fatalf("decode %s: %v", *src, err)
	}

	dst := image.NewNRGBA(image.Rect(0, 0, *size, *size))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)

	w, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	if err := png.Encode(w, dst); err != nil {
		_ = w.Close()
		log.Fatal(err)
	}
	if err := w.Close(); err != nil {
		log.Fatal(err)
	}
}
