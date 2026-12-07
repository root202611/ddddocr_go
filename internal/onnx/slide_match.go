package onnx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"math"
)

func (r *Recognizer) SlideMatch(_ context.Context, targetBytes, backgroundBytes []byte, simpleTarget bool) (map[string]interface{}, error) {
	return r.slideMatchInternal(targetBytes, backgroundBytes, simpleTarget, false)
}

func (r *Recognizer) slideMatchInternal(targetBytes, backgroundBytes []byte, simpleTarget, retried bool) (map[string]interface{}, error) {
	targetImg, _, err := image.Decode(bytes.NewReader(targetBytes))
	if err != nil {
		return nil, fmt.Errorf("decode target: %w", err)
	}
	backgroundImg, _, err := image.Decode(bytes.NewReader(backgroundBytes))
	if err != nil {
		return nil, fmt.Errorf("decode background: %w", err)
	}

	targetY := 0
	if !simpleTarget {
		cropped, x, y, e := extractOpaqueTarget(targetImg)
		if e != nil {
			if retried {
				return nil, e
			}
			return r.slideMatchInternal(targetBytes, backgroundBytes, true, true)
		}
		targetImg = cropped
		_ = x
		targetY = y
	}

	bgEdge := edgeMap(backgroundImg)
	tgEdge := edgeMap(targetImg)

	x, y, w, h, err := templateMatchNCC(bgEdge, tgEdge)
	if err != nil {
		return nil, err
	}

	return map[string]interface{}{
		"target_y": targetY,
		// Keep parity with Python ddddocr.slide_match: target uses max_loc only.
		"target": []int{x, y, x + w, y + h},
	}, nil
}

func extractOpaqueTarget(img image.Image) (image.Image, int, int, error) {
	// Ported from Python ddddocr.get_target logic to keep coordinate parity.
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	starttx := 0
	startty := 0
	endX := 0
	endY := 0

	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			_, _, _, a := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
			if a == 0 {
				if startty != 0 && endY == 0 {
					endY = y
				}
				if starttx != 0 && endX == 0 {
					endX = x
				}
			} else {
				if startty == 0 {
					startty = y
					endY = 0
				} else if y < startty {
					startty = y
					endY = 0
				}
			}
		}
		if starttx == 0 && startty != 0 {
			starttx = x
		}
		if endY != 0 {
			endX = x
		}
	}

	if endX <= starttx || endY <= startty {
		return nil, 0, 0, errors.New("target extraction failed")
	}

	rect := image.Rect(starttx, startty, endX, endY)
	out := image.NewRGBA(image.Rect(0, 0, rect.Dx(), rect.Dy()))
	for y := 0; y < rect.Dy(); y++ {
		for x := 0; x < rect.Dx(); x++ {
			out.Set(x, y, img.At(b.Min.X+rect.Min.X+x, b.Min.Y+rect.Min.Y+y))
		}
	}
	return out, starttx, startty, nil
}

func edgeMap(img image.Image) [][]float64 {
	gray := toGray2D(img)
	h := len(gray)
	w := len(gray[0])
	out := make([][]float64, h)
	for y := range out {
		out[y] = make([]float64, w)
	}

	gxK := [3][3]float64{{-1, 0, 1}, {-2, 0, 2}, {-1, 0, 1}}
	gyK := [3][3]float64{{-1, -2, -1}, {0, 0, 0}, {1, 2, 1}}

	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			var gx, gy float64
			for ky := -1; ky <= 1; ky++ {
				for kx := -1; kx <= 1; kx++ {
					v := gray[y+ky][x+kx]
					gx += v * gxK[ky+1][kx+1]
					gy += v * gyK[ky+1][kx+1]
				}
			}
			mag := math.Sqrt(gx*gx + gy*gy)
			if mag > 80 {
				out[y][x] = 255
			} else {
				out[y][x] = 0
			}
		}
	}
	return out
}

func toGray2D(img image.Image) [][]float64 {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	out := make([][]float64, h)
	for y := 0; y < h; y++ {
		out[y] = make([]float64, w)
		for x := 0; x < w; x++ {
			g := color.GrayModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.Gray)
			out[y][x] = float64(g.Y)
		}
	}
	return out
}

func templateMatchNCC(bg, tpl [][]float64) (int, int, int, int, error) {
	bh, bw := len(bg), len(bg[0])
	th, tw := len(tpl), len(tpl[0])
	if th <= 0 || tw <= 0 || th > bh || tw > bw {
		return 0, 0, 0, 0, errors.New("invalid template size")
	}

	tMean, tNorm := meanNorm(tpl)
	bestScore := -2.0
	bestX, bestY := 0, 0

	for y := 0; y <= bh-th; y++ {
		for x := 0; x <= bw-tw; x++ {
			pMean, pNorm := patchMeanNorm(bg, x, y, tw, th)
			if tNorm == 0 || pNorm == 0 {
				continue
			}
			var num float64
			for j := 0; j < th; j++ {
				for i := 0; i < tw; i++ {
					num += (tpl[j][i] - tMean) * (bg[y+j][x+i] - pMean)
				}
			}
			score := num / (tNorm * pNorm)
			if score > bestScore {
				bestScore = score
				bestX, bestY = x, y
			}
		}
	}
	return bestX, bestY, tw, th, nil
}

func meanNorm(m [][]float64) (float64, float64) {
	h := len(m)
	w := len(m[0])
	var sum float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sum += m[y][x]
		}
	}
	mean := sum / float64(w*h)
	var sq float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			d := m[y][x] - mean
			sq += d * d
		}
	}
	return mean, math.Sqrt(sq)
}

func patchMeanNorm(bg [][]float64, sx, sy, w, h int) (float64, float64) {
	var sum float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			sum += bg[sy+y][sx+x]
		}
	}
	mean := sum / float64(w*h)
	var sq float64
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			d := bg[sy+y][sx+x] - mean
			sq += d * d
		}
	}
	return mean, math.Sqrt(sq)
}
