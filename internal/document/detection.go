package document

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
)

const (
	detMaxPixels     = 25_000_000
	detMaxCandidates = 1000
)

// DetectionBoxes implements the calibrated RapidOCR 3.4.2 DB postprocessor.
// It returns reading-ordered detections, without merging them into lines.
// Unlike RETR_LIST, only external contours are candidates: hole contours and
// islands enclosed by holes are deliberately omitted. Row extrema have exactly
// the same convex hull as all the component's boundary pixel centers.
func DetectionBoxes(ctx context.Context, probabilities []float32, mapWidth, mapHeight, originalWidth, originalHeight int) ([]Box, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if mapWidth <= 0 || mapHeight <= 0 || originalWidth <= 0 || originalHeight <= 0 {
		return nil, fmt.Errorf("detection: dimensions must be positive")
	}
	if mapWidth > detMaxPixels/mapHeight {
		return nil, fmt.Errorf("detection: probability map exceeds %d pixels", detMaxPixels)
	}
	n := mapWidth * mapHeight
	if len(probabilities) != n {
		return nil, fmt.Errorf("detection: got %d probabilities for %dx%d map", len(probabilities), mapWidth, mapHeight)
	}
	// Bits: foreground, visited foreground, exterior (4-connected) background.
	mask := make([]byte, n)
	for i, p := range probabilities {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if !detFinite(float64(p)) {
			return nil, fmt.Errorf("detection: nonfinite probability at %d", i)
		}
		if p <= float32(.3) {
			continue
		}
		// cv2.dilate 2x2, default anchor (1,1): expand right and down.
		mask[i] |= 1
		right, down := i%mapWidth+1 < mapWidth, i/mapWidth+1 < mapHeight
		if right {
			mask[i+1] |= 1
		}
		if down {
			mask[i+mapWidth] |= 1
			if right {
				mask[i+mapWidth+1] |= 1
			}
		}
	}
	if mapWidth == 1 || mapHeight == 1 {
		return []Box{}, ctx.Err() // All contour pixel centers are collinear.
	}
	queue := make([]uint32, 0, min(n, 4096))
	enqueueOutside := func(i int) {
		if mask[i] == 0 {
			mask[i] = 4
			queue = append(queue, uint32(i))
		}
	}
	for x := 0; x < mapWidth; x++ {
		if x&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		enqueueOutside(x)
		enqueueOutside((mapHeight-1)*mapWidth + x)
	}
	for y := 0; y < mapHeight; y++ {
		if y&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		enqueueOutside(y * mapWidth)
		enqueueOutside(y*mapWidth + mapWidth - 1)
	}
	for head := 0; head < len(queue); head++ {
		if head&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		i := int(queue[head])
		x, y := i%mapWidth, i/mapWidth
		if x > 0 {
			enqueueOutside(i - 1)
		}
		if x+1 < mapWidth {
			enqueueOutside(i + 1)
		}
		if y > 0 {
			enqueueOutside(i - mapWidth)
		}
		if y+1 < mapHeight {
			enqueueOutside(i + mapWidth)
		}
	}
	rowMin, rowMax := make([]int32, mapHeight), make([]int32, mapHeight)
	for y := range rowMin {
		rowMin[y], rowMax[y] = int32(mapWidth), -1
	}
	type candidate struct {
		box     Box
		shorter float64
	}
	var candidates [detMaxCandidates]candidate
	count := 0
	for seed := 0; seed < n; seed++ {
		if seed&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		if mask[seed]&3 != 1 {
			continue
		}
		queue = append(queue[:0], uint32(seed))
		mask[seed] |= 2
		ymin, ymax := mapHeight, 0
		external := false
		for head := 0; head < len(queue); head++ {
			if head&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			i := int(queue[head])
			x, y := i%mapWidth, i/mapWidth
			rowMin[y], rowMax[y] = min(rowMin[y], int32(x)), max(rowMax[y], int32(x))
			ymin, ymax = min(ymin, y), max(ymax, y)
			if x == 0 || y == 0 || x == mapWidth-1 || y == mapHeight-1 {
				external = true
			}
			for ny := max(0, y-1); ny <= min(mapHeight-1, y+1); ny++ {
				for nx := max(0, x-1); nx <= min(mapWidth-1, x+1); nx++ {
					ni := ny*mapWidth + nx
					if mask[ni]&3 == 1 {
						mask[ni] |= 2
						queue = append(queue, uint32(ni))
					} else if (nx == x || ny == y) && mask[ni]&4 != 0 {
						external = true
					}
				}
			}
		}
		// Reduce y-monotone row extrema to convex chains before sorting,
		// without boundary subsampling or a vertex cap. Tall, narrow maps
		// would otherwise retain millions of redundant collinear points.
		var leftChain, rightChain []Point
		for y := ymin; y <= ymax; y++ {
			if y&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			if external {
				l, r := Point{float64(rowMin[y]), float64(y)}, Point{float64(rowMax[y]), float64(y)}
				for len(leftChain) >= 2 && detCross(leftChain[len(leftChain)-2], leftChain[len(leftChain)-1], l) >= 0 {
					leftChain = leftChain[:len(leftChain)-1]
				}
				for len(rightChain) >= 2 && detCross(rightChain[len(rightChain)-2], rightChain[len(rightChain)-1], r) <= 0 {
					rightChain = rightChain[:len(rightChain)-1]
				}
				leftChain, rightChain = append(leftChain, l), append(rightChain, r)
			}
			rowMin[y], rowMax[y] = int32(mapWidth), -1
		}
		if !external {
			continue
		}
		box, shorter, err := detMinAreaBox(ctx, append(leftChain, rightChain...))
		if err != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// RETR_LIST external contours are in reverse raster discovery order.
		// Keep the last 1000 before size/score filtering (tiny contours count).
		candidates[count%detMaxCandidates] = candidate{box, shorter}
		count++
	}
	boxes := make([]Box, 0, min(count, detMaxCandidates))
	for k := 0; k < min(count, detMaxCandidates); k++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := candidates[(count-1-k)%detMaxCandidates]
		if c.shorter < 3 {
			continue
		}
		score, err := detBoxScore(ctx, probabilities, mapWidth, mapHeight, c.box)
		if err != nil {
			return nil, err
		}
		if score < .5 {
			continue
		}
		expanded := detUnclip(c.box)
		box, shorter, err := detMinAreaBox(ctx, expanded)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			continue
		}
		if shorter < 5 {
			continue
		}
		for i := range box {
			box[i][0] = min(float64(originalWidth), max(0, math.RoundToEven(box[i][0]/float64(mapWidth)*float64(originalWidth))))
			box[i][1] = min(float64(originalHeight), max(0, math.RoundToEven(box[i][1]/float64(mapHeight)*float64(originalHeight))))
		}
		box = detOrderBox(box)
		if math.Floor(detDistance(box[0], box[1])) <= 3 || math.Floor(detDistance(box[0], box[3])) <= 3 {
			continue
		}
		boxes = append(boxes, box)
	}
	if err := detSortBoxes(ctx, boxes); err != nil {
		return nil, err
	}
	return boxes, nil
}

// MinAreaBox returns TL/TR/BR/BL and the shorter side of the minimum-area
// enclosing rectangle. It does not mutate points; degenerate input is an error.
// The monotone hull is O(n log n), followed by O(h) rotating support calipers.
func MinAreaBox(points []Point) (Box, float64, error) {
	return detMinAreaBox(context.Background(), points)
}

func detMinAreaBox(ctx context.Context, points []Point) (Box, float64, error) {
	if err := ctx.Err(); err != nil {
		return Box{}, 0, err
	}
	if len(points) < 3 {
		return Box{}, 0, errors.New("detection: rectangle needs three noncollinear points")
	}
	origin := points[0]
	translated := make([]Point, len(points))
	for i, p := range points {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return Box{}, 0, err
			}
		}
		for axis := range p {
			v := p[axis] - origin[axis]
			if !detFinite(p[axis]) || !detFinite(v) || math.Abs(v) > math.Sqrt(math.MaxFloat64)/8 {
				return Box{}, 0, errors.New("detection: nonfinite or overflowing geometry")
			}
			translated[i][axis] = v
		}
	}
	hull, err := detHull(ctx, translated)
	if err != nil {
		return Box{}, 0, err
	}
	if len(hull) < 3 {
		return Box{}, 0, errors.New("detection: degenerate rectangle")
	}
	dot := func(p, u Point) float64 { return p[0]*u[0] + p[1]*u[1] }
	indices := [4]int{}
	bestArea, shorter := math.Inf(1), 0.0
	var best Box
	for i, a := range hull {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return Box{}, 0, err
			}
		}
		b := hull[(i+1)%len(hull)]
		length := detDistance(a, b)
		u := Point{(b[0] - a[0]) / length, (b[1] - a[1]) / length}
		v := Point{-u[1], u[0]}
		directions := [4]Point{{-u[0], -u[1]}, u, {-v[0], -v[1]}, v}
		for side, direction := range directions {
			if i == 0 {
				for j := range hull {
					if dot(hull[j], direction) > dot(hull[indices[side]], direction) {
						indices[side] = j
					}
				}
			} else {
				for steps := 0; steps < len(hull); steps++ {
					next := (indices[side] + 1) % len(hull)
					if dot(hull[next], direction) <= dot(hull[indices[side]], direction) {
						break
					}
					indices[side] = next
				}
			}
		}
		x0, x1 := dot(hull[indices[0]], u), dot(hull[indices[1]], u)
		y0, y1 := dot(hull[indices[2]], v), dot(hull[indices[3]], v)
		area := (x1 - x0) * (y1 - y0)
		if area <= 0 || !detFinite(area) || (detFinite(bestArea) && area >= bestArea-1e-12*bestArea) {
			continue
		}
		bestArea, shorter = area, min(x1-x0, y1-y0)
		for j, p := range [4]Point{{x0, y0}, {x1, y0}, {x1, y1}, {x0, y1}} {
			best[j] = Point{origin[0] + p[0]*u[0] + p[1]*v[0], origin[1] + p[0]*u[1] + p[1]*v[1]}
		}
	}
	if !detFinite(bestArea) || shorter <= 0 {
		return Box{}, 0, errors.New("detection: degenerate rectangle")
	}
	for _, p := range best {
		if !detFinite(p[0]) || !detFinite(p[1]) {
			return Box{}, 0, errors.New("detection: overflowing rectangle")
		}
	}
	return detOrderBox(best), shorter, nil
}

// detHull consumes its private point slice.
func detHull(ctx context.Context, points []Point) ([]Point, error) {
	sort.Slice(points, func(i, j int) bool {
		return points[i][0] < points[j][0] || (points[i][0] == points[j][0] && points[i][1] < points[j][1])
	})
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hull := make([]Point, 0, len(points)+1)
	for i, p := range points {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for len(hull) >= 2 && detCross(hull[len(hull)-2], hull[len(hull)-1], p) <= 0 {
			hull = hull[:len(hull)-1]
		}
		hull = append(hull, p)
	}
	lower := len(hull)
	for i := len(points) - 2; i >= 0; i-- {
		if i&4095 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		p := points[i]
		for len(hull) > lower && detCross(hull[len(hull)-2], hull[len(hull)-1], p) <= 0 {
			hull = hull[:len(hull)-1]
		}
		hull = append(hull, p)
	}
	if len(hull) > 1 {
		hull = hull[:len(hull)-1]
	}
	return hull, nil
}

func detOrderBox(box Box) Box {
	sort.SliceStable(box[:], func(i, j int) bool {
		return box[i][0] < box[j][0] || (box[i][0] == box[j][0] && box[i][1] < box[j][1])
	})
	if box[0][1] > box[1][1] {
		box[0], box[1] = box[1], box[0]
	}
	if box[2][1] > box[3][1] {
		box[2], box[3] = box[3], box[2]
	}
	return Box{box[0], box[2], box[3], box[1]}
}

func detDistance(a, b Point) float64 { return math.Hypot(a[0]-b[0], a[1]-b[1]) }
func detFinite(v float64) bool       { return !math.IsNaN(v) && !math.IsInf(v, 0) }
func detCross(a, b, c Point) float64 {
	return (b[0]-a[0])*(c[1]-a[1]) - (b[1]-a[1])*(c[0]-a[0])
}

// detBoxScore rasterizes integer-cast corners, including LINE_8 boundaries.
// Interior scan conversion uses OpenCV's 16-bit fixed-point edge convention.
func detBoxScore(ctx context.Context, probabilities []float32, w, h int, box Box) (float64, error) {
	xmin, ymin, xmax, ymax := box[0][0], box[0][1], box[0][0], box[0][1]
	for _, p := range box[1:] {
		xmin, ymin = min(xmin, p[0]), min(ymin, p[1])
		xmax, ymax = max(xmax, p[0]), max(ymax, p[1])
	}
	x0, y0 := max(0, int(math.Floor(xmin))), max(0, int(math.Floor(ymin)))
	x1, y1 := min(w-1, int(math.Ceil(xmax))), min(h-1, int(math.Ceil(ymax)))
	if x1 < x0 || y1 < y0 {
		return 0, nil
	}
	type pixel struct{ x, y int }
	clipLine := func(a, b pixel) (pixel, pixel, bool) {
		ends := [2]pixel{a, b}
		outsideTogether := func() bool {
			return (ends[0].x < 0 && ends[1].x < 0) || (ends[0].x > x1-x0 && ends[1].x > x1-x0) ||
				(ends[0].y < 0 && ends[1].y < 0) || (ends[0].y > y1-y0 && ends[1].y > y1-y0)
		}
		if outsideTogether() {
			return a, b, false
		}
		for i := range ends {
			p, q := &ends[i], ends[1-i]
			clippedY := min(y1-y0, max(0, p.y))
			if clippedY != p.y {
				p.x += int(float64(clippedY-p.y) * float64(q.x-p.x) / float64(q.y-p.y))
				p.y = clippedY
			}
		}
		if outsideTogether() {
			return a, b, false
		}
		for i := range ends {
			p, q := &ends[i], ends[1-i]
			clippedX := min(x1-x0, max(0, p.x))
			if clippedX != p.x {
				p.y += int(float64(clippedX-p.x) * float64(q.y-p.y) / float64(q.x-p.x))
				p.x = clippedX
			}
		}
		return ends[0], ends[1], true
	}
	var corners [4]pixel
	for i, p := range box {
		corners[i] = pixel{int(p[0] - float64(x0)), int(p[1] - float64(y0))}
	}
	left, right := make([]int, y1-y0+1), make([]int, y1-y0+1)
	for y := range left {
		left[y], right[y] = x1-x0+1, -1
	}
	mark := func(x, y int) {
		if y >= 0 && y < len(left) && x >= 0 && x <= x1-x0 {
			left[y], right[y] = min(left[y], x), max(right[y], x)
		}
	}
	const unit int64 = 1 << 16
	for i, a := range corners {
		b := corners[(i+1)%4]
		edgeA, edgeB := a, b
		a, b, visible := clipLine(a, b)
		// LINE_8 chooses the left-to-right direction, including tie pixels.
		if a.x > b.x {
			a, b = b, a
		}
		dx, dy := b.x-a.x, b.y-a.y
		sy := 1
		if dy < 0 {
			sy, dy = -1, -dy
		}
		x, y := a.x, a.y
		major, minor := max(dx, dy), min(dx, dy)
		errLine := major - 2*minor
		for step := 0; visible && step <= major; step++ {
			if step&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
			}
			mark(x, y)
			increment := errLine < 0
			errLine -= 2 * minor
			if increment {
				errLine += 2 * major
			}
			if dx >= dy {
				x++
				if increment {
					y += sy
				}
			} else {
				y += sy
				if increment {
					x++
				}
			}
		}
		a, b = edgeA, edgeB
		if a.y == b.y {
			continue
		}
		if a.y > b.y {
			a, b = b, a
		}
		slope := int64(b.x-a.x) * unit / int64(b.y-a.y)
		for y := max(0, a.y); y < min(len(left), b.y); y++ {
			if y&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
			}
			fixedX := int64(a.x)*unit + int64(y-a.y)*slope
			// Fill between ceil(left edge) and floor(right edge); boundary
			// rasterization above supplies the intervening fractional pixels.
			ceilX, floorX := int((fixedX+unit-1)>>16), int(fixedX>>16)
			left[y], right[y] = min(left[y], ceilX), max(right[y], floorX)
		}
	}
	sum, count := 0.0, 0
	for y := range left {
		for x := max(0, left[y]); x <= min(x1-x0, right[y]); x++ {
			if count&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
			}
			sum += float64(probabilities[(y+y0)*w+x+x0])
			count++
		}
	}
	if count == 0 {
		return 0, nil
	}
	return sum / float64(count), nil
}

// detUnclip mirrors Clipper's integer input truncation, default arc tolerance
// .25, round joins and half-away-from-zero output rounding. Float64 minimum
// rectangles (rather than cv2 float32) can change a truncation at an integer
// boundary; equal-area orientation ties can also differ. No C/Python runtime.
func detUnclip(box Box) []Point {
	area, perimeter := 0.0, 0.0
	var corners, normals [4]Point
	for i, p := range box {
		q := box[(i+1)%4]
		area += (p[0]-box[0][0])*(q[1]-box[0][1]) - (p[1]-box[0][1])*(q[0]-box[0][0])
		perimeter += detDistance(p, q)
		corners[i] = Point{math.Trunc(p[0]), math.Trunc(p[1])}
	}
	distance := math.Abs(area) * .5 * 1.6 / perimeter
	if !detFinite(distance) || distance <= 0 {
		return nil
	}
	for i, p := range corners {
		q := corners[(i+1)%4]
		length := detDistance(p, q)
		if length == 0 {
			return nil
		}
		normals[i] = Point{(q[1] - p[1]) / length, (p[0] - q[0]) / length}
	}
	tolerance := min(.25, distance*.25)
	steps := math.Pi / math.Acos(1-tolerance/distance)
	angleStep := 2 * math.Pi / steps
	sinStep, cosStep := math.Sincos(angleStep)
	stepsPerRad := steps / (2 * math.Pi)
	result := make([]Point, 0, int(steps)+8)
	for i, p := range corners {
		previous, next := normals[(i+3)%4], normals[i]
		angle := math.Atan2(previous[0]*next[1]-next[0]*previous[1], previous[0]*next[0]+previous[1]*next[1])
		count := max(1, int(math.Round(stepsPerRad*math.Abs(angle))))
		x, y := previous[0], previous[1]
		for j := 0; j < count; j++ {
			result = append(result, Point{math.Round(p[0] + x*distance), math.Round(p[1] + y*distance)})
			x, y = x*cosStep-y*sinStep, x*sinStep+y*cosStep
		}
		result = append(result, Point{math.Round(p[0] + next[0]*distance), math.Round(p[1] + next[1]*distance)})
	}
	return result
}

func detSortBoxes(ctx context.Context, boxes []Box) error {
	sort.SliceStable(boxes, func(i, j int) bool {
		return boxes[i][0][1] < boxes[j][0][1] || (boxes[i][0][1] == boxes[j][0][1] && boxes[i][0][0] < boxes[j][0][0])
	})
	for i := 1; i < len(boxes); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		for j := i; j > 0 && math.Abs(boxes[j][0][1]-boxes[j-1][0][1]) < 10 && boxes[j][0][0] < boxes[j-1][0][0]; j-- {
			if j&255 == 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
			}
			boxes[j], boxes[j-1] = boxes[j-1], boxes[j]
		}
	}
	return ctx.Err()
}

// MergeLineBoxes joins the nearest preceding group whose vertical overlap is
// at least .7 of the smaller height and whose horizontal gap is at most three
// smaller heights. Membership is checked against the trailing source box,
// never an inflated group envelope that could bridge another row or column.
// All original vertices, not accumulated enclosing rectangles, define output.
func MergeLineBoxes(ctx context.Context, boxes []Box) ([]Box, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ordered := append([]Box(nil), boxes...)
	for i, box := range ordered {
		if i&255 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		for _, p := range box {
			if !detFinite(p[0]) || !detFinite(p[1]) {
				return nil, errors.New("detection: nonfinite line box")
			}
		}
		if _, _, err := detMinAreaBox(ctx, box[:]); err != nil {
			return nil, err
		}
	}
	if err := detSortBoxes(ctx, ordered); err != nil {
		return nil, err
	}
	type bounds struct{ left, top, right, bottom float64 }
	measure := func(box Box) bounds {
		b := bounds{box[0][0], box[0][1], box[0][0], box[0][1]}
		for _, p := range box[1:] {
			b.left, b.top = min(b.left, p[0]), min(b.top, p[1])
			b.right, b.bottom = max(b.right, p[0]), max(b.bottom, p[1])
		}
		return b
	}
	type group struct {
		vertices []Point
		last     bounds
		original Box
	}
	groups := make([]group, 0, len(ordered))
	for _, box := range ordered {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b := measure(box)
		nearest, bestGap, bestVertical := -1, math.Inf(1), math.Inf(1)
		for i, g := range groups {
			if i&255 == 0 {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
			}
			a := g.last
			height := min(a.bottom-a.top, b.bottom-b.top)
			overlap := min(a.bottom, b.bottom) - max(a.top, b.top)
			gap := max(0, b.left-a.right)
			if height <= 0 || overlap < .7*height || gap > 3*height || b.left < a.left {
				continue
			}
			vertical := math.Abs((a.top+a.bottom)*.5 - (b.top+b.bottom)*.5)
			if gap < bestGap || (gap == bestGap && vertical < bestVertical) {
				nearest, bestGap, bestVertical = i, gap, vertical
			}
		}
		if nearest < 0 {
			groups = append(groups, group{append([]Point(nil), box[:]...), b, box})
		} else {
			g := &groups[nearest]
			g.vertices = append(g.vertices, box[:]...)
			g.last = b
		}
	}
	result := make([]Box, 0, len(groups))
	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		box := g.original
		if len(g.vertices) > 4 {
			var err error
			box, _, err = detMinAreaBox(ctx, g.vertices)
			if err != nil {
				return nil, err
			}
		}
		result = append(result, box)
	}
	if err := detSortBoxes(ctx, result); err != nil {
		return nil, err
	}
	return result, nil
}
