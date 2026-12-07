package onnx

import (
	"image"
	"image/color"
	"testing"
)

func TestTemplateMatchNCC(t *testing.T) {
	bg := image.NewRGBA(image.Rect(0, 0, 120, 60))
	for y := 0; y < 60; y++ {
		for x := 0; x < 120; x++ {
			bg.Set(x, y, color.RGBA{255, 255, 255, 255})
		}
	}
	for y := 20; y < 40; y++ {
		for x := 50; x < 70; x++ {
			bg.Set(x, y, color.RGBA{0, 0, 0, 255})
		}
	}
	tpl := image.NewRGBA(image.Rect(0, 0, 24, 24))
	for y := 0; y < 24; y++ {
		for x := 0; x < 24; x++ {
			tpl.Set(x, y, bg.At(48+x, 18+y))
		}
	}

	x, y, _, _, err := templateMatchNCC(edgeMap(bg), edgeMap(tpl))
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if x < 47 || x > 49 || y < 17 || y > 19 {
		t.Fatalf("unexpected match pos: (%d,%d)", x, y)
	}
}
