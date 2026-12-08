package document

import (
	"context"
	"errors"
	"math"
	"math/rand"
	"reflect"
	"testing"
)

func detTestRect(x0, y0, x1, y1 float64) Box {
	return Box{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}}
}

func detTestPaint(p []float32, w, x0, y0, x1, y1 int, value float32) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			p[y*w+x] = value
		}
	}
}

func detTestBoxNear(t *testing.T, got, want Box, tolerance float64) {
	t.Helper()
	for i := range got {
		for j := range got[i] {
			if math.Abs(got[i][j]-want[i][j]) > tolerance {
				t.Fatalf("box = %v, want %v (+/-%g)", got, want, tolerance)
			}
		}
	}
}

func TestMinAreaBoxRotated(t *testing.T) {
	points := []Point{{20, 30}, {10, 10}, {26, 22}, {4, 18}, {15, 20}, {10, 10}}
	before := append([]Point(nil), points...)
	got, shorter, err := MinAreaBox(points)
	if err != nil {
		t.Fatal(err)
	}
	detTestBoxNear(t, got, Box{{10, 10}, {26, 22}, {20, 30}, {4, 18}}, 1e-9)
	if math.Abs(shorter-10) > 1e-9 {
		t.Fatalf("shorter = %g, want 10", shorter)
	}
	if !reflect.DeepEqual(points, before) {
		t.Fatal("MinAreaBox modified caller's points")
	}
}

func TestMinAreaBoxInvalid(t *testing.T) {
	for _, points := range [][]Point{
		nil, {{0, 0}}, {{0, 0}, {1, 1}}, {{0, 0}, {1, 1}, {2, 2}},
		{{0, 0}, {10, 0}, {math.NaN(), 3}},
		{{0, 0}, {10, 0}, {0, math.Inf(1)}},
		{{-math.MaxFloat64, 0}, {math.MaxFloat64, 0}, {0, 10}},
	} {
		if _, _, err := MinAreaBox(points); err == nil {
			t.Errorf("expected error for %v", points)
		}
	}
}

func TestDetectionBoxesRows(t *testing.T) {
	for _, rows := range []int{2, 3} {
		const w, h = 160, 140
		p := make([]float32, w*h)
		for row := 0; row < rows; row++ {
			detTestPaint(p, w, 20, 20+40*row, 120, 30+40*row, .95)
		}
		boxes, err := DetectionBoxes(context.Background(), p, w, h, w, h)
		if err != nil || len(boxes) != rows {
			t.Fatalf("rows %d: boxes=%v err=%v", rows, boxes, err)
		}
		merged, err := MergeLineBoxes(context.Background(), boxes)
		if err != nil || len(merged) != rows {
			t.Fatalf("distinct rows merged: %v, %v", merged, err)
		}
		for i := 1; i < len(boxes); i++ {
			if boxes[i][0][1] <= boxes[i-1][0][1] {
				t.Fatalf("not in reading order: %v", boxes)
			}
		}
	}
}

func TestDetectionBoxesReferenceRectangle(t *testing.T) {
	// Python cv2.minAreaRect + pyclipper JT_ROUND, delta=200*1.6/60.
	const w, h = 80, 40
	p := make([]float32, w*h)
	detTestPaint(p, w, 10, 10, 30, 20, .9)
	boxes, err := DetectionBoxes(context.Background(), p, w, h, w, h)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("boxes=%v err=%v", boxes, err)
	}
	detTestBoxNear(t, boxes[0], detTestRect(5, 5, 35, 25), 0)
	// 5 * 1/2 is a tie: NumPy round is ties-to-even, not Go math.Round.
	boxes, err = DetectionBoxes(context.Background(), p, w, h, w/2, h/2)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("scaled boxes=%v err=%v", boxes, err)
	}
	detTestBoxNear(t, boxes[0], detTestRect(2, 2, 18, 12), 0)
}

func TestDetectionBoxesScoreAndThreshold(t *testing.T) {
	// Dilation's added bottom/right border counts in score_fast: 200/231.
	for _, tc := range []struct {
		value float32
		want  int
	}{{.3, 0}, {.31, 0}, {.5, 0}, {.55, 0}, {.6, 1}, {.9, 1}} {
		p := make([]float32, 80*40)
		detTestPaint(p, 80, 10, 10, 30, 20, tc.value)
		boxes, err := DetectionBoxes(context.Background(), p, 80, 40, 80, 40)
		if err != nil || len(boxes) != tc.want {
			t.Errorf("value %g: len=%d want=%d err=%v", tc.value, len(boxes), tc.want, err)
		}
	}
	// Uniform .5 scores exactly .5, including the clipped dilated boundary.
	p := make([]float32, 12*8)
	for i := range p {
		p[i] = .5
	}
	boxes, err := DetectionBoxes(context.Background(), p, 12, 8, 12, 8)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("inclusive score threshold: %v %v", boxes, err)
	}
	detTestBoxNear(t, boxes[0], detTestRect(0, 0, 12, 8), 0)
}

func TestDetectionBoxesSizeFilters(t *testing.T) {
	for _, tc := range []struct{ width, height, out, want int }{
		{20, 2, 80, 0}, {20, 3, 80, 1}, {20, 10, 8, 0},
	} {
		p := make([]float32, 80*80)
		detTestPaint(p, 80, 20, 20, 20+tc.width, 20+tc.height, 1)
		boxes, err := DetectionBoxes(context.Background(), p, 80, 80, tc.out, tc.out)
		if err != nil || len(boxes) != tc.want {
			t.Errorf("%+v: boxes=%v err=%v", tc, boxes, err)
		}
	}
}

func TestDetectionBoxesExternalContours(t *testing.T) {
	// A thick ring and disconnected island in its hole: only outer contour.
	const w = 100
	p := make([]float32, w*w)
	detTestPaint(p, w, 10, 10, 90, 90, .95)
	detTestPaint(p, w, 35, 35, 65, 65, 0)
	detTestPaint(p, w, 45, 45, 55, 55, .95)
	boxes, err := DetectionBoxes(context.Background(), p, w, w, w, w)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("outer contour only: %v %v", boxes, err)
	}
}

func TestDetectionBoxesEightConnectivity(t *testing.T) {
	p := make([]float32, 40*40)
	for i := range p {
		p[i] = .29 // Subthreshold background keeps the fast rectangle score >= .5.
	}
	// After dilation these squares meet at one diagonal, not one edge.
	detTestPaint(p, 40, 10, 10, 17, 17, 1)
	detTestPaint(p, 40, 18, 18, 25, 25, 1)
	boxes, err := DetectionBoxes(context.Background(), p, 40, 40, 40, 40)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("8-connected contour: %v %v", boxes, err)
	}
}

func TestDetectionBoxesCandidateOrder(t *testing.T) {
	const w, h = 400, 440
	p := make([]float32, w*h)
	for row := 0; row < 44; row++ {
		for col := 0; col < 40; col++ {
			detTestPaint(p, w, col*10+2, row*10+2, col*10+6, row*10+6, 1)
		}
	}
	boxes, err := DetectionBoxes(context.Background(), p, w, h, w, h)
	if err != nil || len(boxes) != 1000 {
		t.Fatalf("candidate cap: len=%d err=%v", len(boxes), err)
	}
	for _, box := range boxes {
		if box[0][1] < 190 { // RETR_LIST enumerates the bottom-most components first.
			t.Fatalf("candidate limit applied before contour reversal: %v", box)
		}
	}
}

func TestDetectionBoxesInvalid(t *testing.T) {
	for _, dims := range [][4]int{{0, 1, 1, 1}, {-1, 1, 1, 1}, {1, 0, 1, 1}, {1, 1, 0, 1}, {1, 1, 1, -1}, {5001, 5000, 1, 1}, {int(^uint(0) >> 1), 2, 1, 1}, {2, 2, 2, 2}} {
		if _, err := DetectionBoxes(context.Background(), nil, dims[0], dims[1], dims[2], dims[3]); err == nil {
			t.Errorf("expected invalid dimensions/length error: %v", dims)
		}
	}
	for _, value := range []float32{float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1))} {
		p := make([]float32, 100)
		p[99] = value
		if _, err := DetectionBoxes(context.Background(), p, 10, 10, 10, 10); err == nil {
			t.Errorf("accepted %g", value)
		}
	}
	boxes, err := DetectionBoxes(context.Background(), make([]float32, 100), 10, 10, 10, 10)
	if err != nil || len(boxes) != 0 {
		t.Fatalf("empty map: %v %v", boxes, err)
	}
}

func TestMergeLineBoxes(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		in   []Box
		want []Box
	}{
		{"fragments", []Box{detTestRect(40, 12, 60, 22), detTestRect(10, 10, 30, 20)}, []Box{{{10.08849716, 8.67256737}, {60.66371536, 12.04424858}, {59.91150284, 23.32743263}, {9.33628464, 19.95575142}}}},
		{"overlap inclusive", []Box{detTestRect(0, 0, 20, 10), detTestRect(50, 3, 70, 13)}, []Box{{{.07174301, -1.19569540}, {70.59785461, 3.03587055}, {69.92826843, 14.19569397}, {-.59784317, 9.96412849}}}},
		{"different line", []Box{detTestRect(0, 0, 20, 10), detTestRect(25, 4, 45, 14)}, []Box{detTestRect(0, 0, 20, 10), detTestRect(25, 4, 45, 14)}},
		{"far columns", []Box{detTestRect(0, 0, 20, 10), detTestRect(51, 0, 70, 10)}, []Box{detTestRect(0, 0, 20, 10), detTestRect(51, 0, 70, 10)}},
		{"nearest group", []Box{detTestRect(0, 0, 20, 10), detTestRect(100, 0, 120, 10), detTestRect(130, 0, 150, 10)}, []Box{detTestRect(0, 0, 20, 10), detTestRect(100, 0, 150, 10)}},
		{"two baselines", []Box{detTestRect(0, 0, 20, 10), detTestRect(25, 0, 45, 10), detTestRect(0, 15, 20, 25), detTestRect(25, 15, 45, 25)}, []Box{detTestRect(0, 0, 45, 10), detTestRect(0, 15, 45, 25)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := append([]Box(nil), tc.in...)
			got, err := MergeLineBoxes(ctx, tc.in)
			if err != nil || len(got) != len(tc.want) {
				t.Fatalf("got=%v want=%v err=%v", got, tc.want, err)
			}
			for i := range got {
				detTestBoxNear(t, got[i], tc.want[i], 2e-5)
			}
			if !reflect.DeepEqual(tc.in, before) {
				t.Fatal("modified caller's boxes")
			}
		})
	}
}

func TestMergeLineBoxesRowHeuristic(t *testing.T) {
	input := []Box{detTestRect(100, 10, 120, 20), detTestRect(0, 15, 20, 25)}
	got, err := MergeLineBoxes(context.Background(), input)
	if err != nil || len(got) != 2 || got[0] != input[1] || got[1] != input[0] {
		t.Fatalf("within-10px reading order: %v %v", got, err)
	}
}

func TestMergeLineBoxesInvalid(t *testing.T) {
	for _, box := range []Box{{}, {{0, 0}, {10, 0}, {10, math.NaN()}, {0, 10}}, {{0, 0}, {math.Inf(1), 0}, {10, 10}, {0, 10}}} {
		if _, err := MergeLineBoxes(context.Background(), []Box{box}); err == nil {
			t.Errorf("expected error for %v", box)
		}
	}
	if boxes, err := MergeLineBoxes(context.Background(), nil); err != nil || len(boxes) != 0 {
		t.Fatalf("empty boxes: %v %v", boxes, err)
	}
}

func TestDetectionContextCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := DetectionBoxes(ctx, make([]float32, 100), 10, 10, 10, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("DetectionBoxes: %v", err)
	}
	if _, err := MergeLineBoxes(ctx, []Box{detTestRect(0, 0, 10, 10)}); !errors.Is(err, context.Canceled) {
		t.Fatalf("MergeLineBoxes: %v", err)
	}
}

func TestDetectionFastScoreOpenCVFixtures(t *testing.T) {
	// cv2.fillPoly integer-cast, inclusive boundary fixtures generated locally.
	probabilities := make([]float32, 400)
	for i := range probabilities {
		probabilities[i] = float32(i)
	}
	for _, tc := range []struct {
		box        Box
		count, sum int
	}{
		{Box{{3.2, 2.7}, {15.1, 6.9}, {12.9, 14.6}, {1.4, 10.2}}, 123, 20452},
		{Box{{5, 1}, {14, 5}, {10, 14}, {1, 10}}, 116, 18270},
		{Box{{.4, .2}, {12.8, 3.7}, {10.2, 13.9}, {-2.2, 9.8}}, 132, 16865},
		{Box{{2.99, 1.01}, {16.1, 1.1}, {16.01, 9.9}, {2.1, 9.99}}, 135, 14715},
	} {
		got, err := detBoxScore(context.Background(), probabilities, 20, 20, tc.box)
		want := float64(tc.sum) / float64(tc.count)
		if err != nil || math.Abs(got-want) > 1e-10 {
			t.Errorf("box=%v score=%g want=%g err=%v", tc.box, got, want, err)
		}
	}
}

func TestDetectionRoundOffsetOpenCVFixture(t *testing.T) {
	// pyclipper JT_ROUND with default .25 arc tolerance, then cv2.minAreaRect.
	box := Box{{10, 10}, {26, 22}, {20, 30}, {4, 18}}
	expanded := detUnclip(box)
	got, shorter, err := MinAreaBox(expanded)
	if err != nil {
		t.Fatal(err)
	}
	detTestBoxNear(t, got, Box{{9.10480309, 2.78602505}, {33.15720367, 21.17903900}, {20.89519691, 37.21397400}, {-3.15720558, 18.82096100}}, 1e-5)
	if math.Abs(shorter-20.18603516) > 1e-5 {
		t.Fatalf("shorter=%g", shorter)
	}
}

func TestDetectionBoxesRotatedReference(t *testing.T) {
	const w, h = 80, 64
	p := make([]float32, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if a, b := 4*x+3*y, -3*x+4*y; a >= 70 && a <= 170 && b >= 10 && b <= 60 {
				p[y*w+x] = .95
			}
		}
	}
	before := append([]float32(nil), p...)
	boxes, err := DetectionBoxes(context.Background(), p, w, h, w, h)
	if err != nil || len(boxes) != 1 {
		t.Fatalf("boxes=%v err=%v", boxes, err)
	}
	// Python cv2 + pyclipper reference, including clipping after expansion.
	detTestBoxNear(t, boxes[0], Box{{9, 0}, {36, 21}, {21, 40}, {0, 19}}, 0)
	if !reflect.DeepEqual(p, before) {
		t.Fatal("modified caller's probability map")
	}
}

func TestDetectionBoxesFragmentedLines(t *testing.T) {
	const w, h = 160, 80
	p := make([]float32, w*h)
	detTestPaint(p, w, 20, 20, 50, 30, .95)
	detTestPaint(p, w, 65, 20, 95, 30, .95)
	detTestPaint(p, w, 30, 40, 105, 50, .95)
	boxes, err := DetectionBoxes(context.Background(), p, w, h, w, h)
	if err != nil || len(boxes) != 3 {
		t.Fatalf("raw boxes=%v err=%v", boxes, err)
	}
	lines, err := MergeLineBoxes(context.Background(), boxes)
	if err != nil || len(lines) != 2 {
		t.Fatalf("line boxes=%v err=%v", lines, err)
	}
	if lines[0][0][1] >= lines[1][0][1] || lines[0][1][0] < 95 {
		t.Fatalf("unexpected merged line geometry: %v", lines)
	}
}

func TestDetectionBoxesTallNarrowMap(t *testing.T) {
	for _, w := range []int{3, 4} {
		const h = 10000
		p := make([]float32, w*h)
		for i := range p {
			p[i] = 1
		}
		boxes, err := DetectionBoxes(context.Background(), p, w, h, w, h)
		if err != nil {
			t.Fatal(err)
		}
		if w == 3 {
			if len(boxes) != 0 {
				t.Fatalf("subminimum map width: %v", boxes)
			}
		} else {
			if len(boxes) != 1 {
				t.Fatalf("narrow map: %v", boxes)
			}
			detTestBoxNear(t, boxes[0], detTestRect(0, 0, 4, h), 0)
		}
		p[len(p)-1] = float32(math.NaN())
		if _, err := DetectionBoxes(context.Background(), p, w, h, w, h); err == nil {
			t.Fatal("even subminimum maps must validate every probability")
		}
	}
}

func TestMinAreaBoxCalipersAgainstExhaustiveSearch(t *testing.T) {
	random := rand.New(rand.NewSource(42))
	for trial := 0; trial < 150; trial++ {
		points := make([]Point, 3+random.Intn(30))
		for i := range points {
			points[i] = Point{random.Float64()*100 - 50, random.Float64()*100 - 50}
		}
		box, shorter, err := MinAreaBox(points)
		if err != nil {
			t.Fatal(err)
		}
		best := math.Inf(1)
		// Independent oracle: every pair direction, projecting every point.
		for i, a := range points {
			for _, b := range points[i+1:] {
				length := math.Hypot(b[0]-a[0], b[1]-a[1])
				ux, uy := (b[0]-a[0])/length, (b[1]-a[1])/length
				x0, x1, y0, y1 := math.Inf(1), math.Inf(-1), math.Inf(1), math.Inf(-1)
				for _, p := range points {
					x, y := p[0]*ux+p[1]*uy, -p[0]*uy+p[1]*ux
					x0, x1, y0, y1 = min(x0, x), max(x1, x), min(y0, y), max(y1, y)
				}
				best = min(best, (x1-x0)*(y1-y0))
			}
		}
		width, height := detDistance(box[0], box[1]), detDistance(box[0], box[3])
		if math.Abs(width*height-best) > 1e-8 || math.Abs(shorter-min(width, height)) > 1e-8 {
			t.Fatalf("trial=%d area=%g oracle=%g shorter=%g box=%v", trial, width*height, best, shorter, box)
		}
		for _, p := range points {
			for i, a := range box {
				b := box[(i+1)%4]
				if cross := (b[0]-a[0])*(p[1]-a[1]) - (b[1]-a[1])*(p[0]-a[0]); cross < -1e-8 {
					t.Fatalf("point %v not contained in %v", p, box)
				}
			}
		}
	}
}

type detTestCancelContext struct {
	context.Context
	remaining int
}

func (c *detTestCancelContext) Err() error {
	c.remaining--
	if c.remaining <= 0 {
		return context.Canceled
	}
	return nil
}

func TestDetectionContextCanceledDuringWork(t *testing.T) {
	ctx := &detTestCancelContext{context.Background(), 10}
	if _, err := DetectionBoxes(ctx, make([]float32, 1000*1000), 1000, 1000, 1000, 1000); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel while processing map: %v", err)
	}
	boxes := make([]Box, 200)
	for i := range boxes {
		boxes[i] = detTestRect(float64(i*100), 0, float64(i*100+10), 10)
	}
	ctx = &detTestCancelContext{context.Background(), 40}
	if _, err := MergeLineBoxes(ctx, boxes); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel while processing groups: %v", err)
	}
}

func BenchmarkMinAreaBoxLargeHull(b *testing.B) {
	points := make([]Point, 4096)
	for i := range points {
		a := float64(i) * 2 * math.Pi / float64(len(points))
		points[i] = Point{500 * math.Cos(a), 500 * math.Sin(a)}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := MinAreaBox(points); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkDetectionBoxesTextMap(b *testing.B) {
	const w, h = 736, 736
	p := make([]float32, w*h)
	for y := 20; y < 700; y += 35 {
		for x := 20; x < 650; x += 100 {
			detTestPaint(p, w, x, y, x+70, y+12, .95)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := DetectionBoxes(context.Background(), p, w, h, w, h); err != nil {
			b.Fatal(err)
		}
	}
}
