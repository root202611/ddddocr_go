package onnx

import (
	"context"
	"math"
	"testing"
)

func TestCTCDecodeRetainsSpaceAndBlankSeparatedRepeats(t *testing.T) {
	// a,a,blank,a,space,b: adjacent repeated tokens collapse, blank-separated do not.
	classes := []string{"", "a", "b", " "}
	ids := []int{1, 1, 0, 1, 3, 2}
	values := make([]float32, len(ids)*len(classes))
	for i, id := range ids {
		values[i*len(classes)+id] = .9
	}
	text, score, err := decodeDocumentCTC(context.Background(), values, len(ids), classes)
	if err != nil || text != "aa b" || math.Abs(score-.9) > .00001 {
		t.Fatalf("%q %.5f %v", text, score, err)
	}
}
func TestCTCDecodeRejectsInvalidTensors(t *testing.T) {
	for _, values := range [][]float32{nil, {float32(math.NaN()), 1}, {float32(math.Inf(1)), 1}} {
		if _, _, err := decodeDocumentCTC(context.Background(), values, 1, []string{"", "a"}); err == nil {
			t.Fatal("invalid tensor accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := decodeDocumentCTC(ctx, []float32{0, 1}, 1, []string{"", "a"}); err == nil {
		t.Fatal("cancellation ignored")
	}
}
