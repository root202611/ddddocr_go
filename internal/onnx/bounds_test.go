package onnx

import (
	"context"
	"image"
	"math"
	"testing"

	"ocr_api/internal/document"
)

func boundsTestMergedBox(t *testing.T) document.Box {
	t.Helper()
	boxes := []document.Box{
		{{0, 0}, {40, 4}, {39, 14}, {0, 10}},
		{{45, 4}, {85, 8}, {84, 18}, {44, 14}},
	}
	merged, err := document.MergeLineBoxes(context.Background(), boxes)
	if err != nil || len(merged) != 1 {
		t.Fatalf("merged=%v err=%v", merged, err)
	}
	t.Logf("merged source boxes in 100x30 image: %v", merged[0])
	return merged[0]
}

func TestDocumentMergedBoxCropBounds(t *testing.T) {
	box := boundsTestMergedBox(t)
	// The enclosing rectangle may cross the frame even though every source
	// vertex is inside. Keep that rectangle for BORDER_REPLICATE sampling.
	src := image.NewNRGBA(image.Rect(0, 0, 100, 30))
	crop, err := document.CropPerspective(context.Background(), src, box, 25_000_000)
	if err != nil {
		t.Fatalf("valid merged rectangle must crop with BORDER_REPLICATE; kind=%s err=%v", document.KindOf(err), err)
	}
	if crop == nil || crop.Bounds().Dx() < 1 || crop.Bounds().Dy() < 1 {
		t.Fatalf("empty merged crop: %v", crop)
	}
}

func TestBoundedDocumentBoxClampsWithoutChangingCropGeometry(t *testing.T) {
	box := boundsTestMergedBox(t)
	original := box
	bounded, err := boundedDocumentBox(box, 100, 30)
	if err != nil {
		t.Fatal(err)
	}
	for i, point := range original {
		want := document.Point{min(100, max(0, point[0])), min(30, max(0, point[1]))}
		if bounded[i] != want {
			t.Fatalf("corner %d = %v, want %v", i, bounded[i], want)
		}
	}
	if box != original {
		t.Fatal("export bounding changed the rectangle used for cropping")
	}
	if bounded[3][0] != 0 || box[3][0] >= 0 {
		t.Fatalf("expected distinct export/crop coordinates: bounded=%v crop=%v", bounded, box)
	}
}

func TestBoundedDocumentBoxPreservesInclusiveFrame(t *testing.T) {
	for _, box := range []document.Box{
		{{0, 0}, {100, 0}, {100, 30}, {0, 30}},
		{{2.5, 1.5}, {95, 5}, {94, 20}, {1, 15}},
	} {
		got, err := boundedDocumentBox(box, 100, 30)
		if err != nil || got != box {
			t.Fatalf("in-bounds box changed: got=%v want=%v err=%v", got, box, err)
		}
	}
	box := document.Box{{-2, -1}, {105, -1}, {105, 35}, {-2, 35}}
	want := document.Box{{0, 0}, {100, 0}, {100, 30}, {0, 30}}
	got, err := boundedDocumentBox(box, 100, 30)
	if err != nil || got != want {
		t.Fatalf("frame clamp: got=%v want=%v err=%v", got, want, err)
	}
}

func TestBoundedDocumentBoxRejectsInvalidDimensionsAndNonfinite(t *testing.T) {
	valid := document.Box{{0, 0}, {20, 0}, {20, 10}, {0, 10}}
	for _, dimensions := range [][2]int{{0, 30}, {100, 0}, {-1, 30}, {100, -1}} {
		if _, err := boundedDocumentBox(valid, dimensions[0], dimensions[1]); err == nil {
			t.Errorf("accepted dimensions %v", dimensions)
		}
	}
	for corner := range valid {
		for axis := range valid[corner] {
			for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
				box := valid
				box[corner][axis] = value
				if _, err := boundedDocumentBox(box, 100, 30); err == nil {
					t.Errorf("accepted nonfinite corner=%d axis=%d value=%g", corner, axis, value)
				}
			}
		}
	}
}
