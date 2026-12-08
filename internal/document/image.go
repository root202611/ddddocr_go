package document

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"math"
)

// DecodeImage accepts PNG/JPEG signatures only, applies EXIF orientation, and
// returns an opaque, white-composited raster with a zero-based origin.
func DecodeImage(ctx context.Context, data []byte, maxPixels int64) (*image.NRGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, Fail(InvalidInput, "image data is empty", nil)
	}
	if maxPixels <= 0 {
		return nil, Fail(InvalidInput, "pixel limit must be positive", nil)
	}
	var config func(io.Reader) (image.Config, error)
	var decode func(io.Reader) (image.Image, error)
	isJPEG := false
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		config, decode = png.DecodeConfig, png.Decode
	case bytes.HasPrefix(data, []byte{0xff, 0xd8}):
		config, decode, isJPEG = jpeg.DecodeConfig, jpeg.Decode, true
	default:
		return nil, Fail(Unsupported, "only PNG and JPEG images are supported", nil)
	}
	reader := func() io.Reader { return &imageContextReader{ctx, bytes.NewReader(data)} }
	cfg, err := config(reader())
	if err != nil {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		return nil, Fail(Unprocessable, "invalid image header", err)
	}
	// DecodeConfig must precede Decode: compressed, oversized images must never
	// reach the decoder's full raster allocation. Rotation preserves this product.
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, Fail(Unprocessable, "invalid image dimensions", nil)
	}
	if err = imageAllocation(cfg.Width, cfg.Height, maxPixels); err != nil {
		return nil, err
	}
	orientation := 1
	if isJPEG {
		orientation, err = jpegOrientation(ctx, data)
		if err != nil {
			return nil, err
		}
	}
	raw, err := decode(reader())
	if err != nil {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		return nil, Fail(Unprocessable, "cannot decode image", err)
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if raw.Bounds().Dx() != cfg.Width || raw.Bounds().Dy() != cfg.Height {
		return nil, Fail(Unprocessable, "image dimensions changed while decoding", nil)
	}
	w, h := cfg.Width, cfg.Height
	if orientation >= 5 {
		w, h = h, w
	}
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		for x := 0; x < w; x++ {
			sx, sy := x, y
			switch orientation {
			case 2:
				sx = cfg.Width - 1 - x
			case 3:
				sx, sy = cfg.Width-1-x, cfg.Height-1-y
			case 4:
				sy = cfg.Height - 1 - y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, cfg.Height-1-x
			case 7:
				sx, sy = cfg.Width-1-y, cfg.Height-1-x
			case 8:
				sx, sy = cfg.Width-1-y, x
			}
			// NRGBA is straight alpha, unlike Color.RGBA's premultiplied channels.
			// Composite exactly once, rounding to the closest 8-bit value.
			c := whiteImageColor(raw.At(sx+raw.Bounds().Min.X, sy+raw.Bounds().Min.Y))
			i := y*out.Stride + 4*x
			out.Pix[i] = c.R
			out.Pix[i+1] = c.G
			out.Pix[i+2] = c.B
			out.Pix[i+3] = 255
		}
	}
	return out, nil
}

func whiteImageColor(pixel color.Color) color.NRGBA {
	if c, ok := pixel.(color.NRGBA64); ok {
		// Composite at native precision; reducing to 8 bits first loses light text.
		a := uint64(c.A)
		const divisor = 65535 * 257
		blend := func(v uint16) uint8 {
			return uint8((uint64(v)*a + 65535*(65535-a) + divisor/2) / divisor)
		}
		return color.NRGBA{blend(c.R), blend(c.G), blend(c.B), 255}
	}
	c := color.NRGBAModel.Convert(pixel).(color.NRGBA)
	a := uint32(c.A)
	return color.NRGBA{
		uint8((uint32(c.R)*a + 255*(255-a) + 127) / 255),
		uint8((uint32(c.G)*a + 255*(255-a) + 127) / 255),
		uint8((uint32(c.B)*a + 255*(255-a) + 127) / 255), 255,
	}
}

type imageContextReader struct {
	ctx    context.Context
	reader *bytes.Reader
}

func (r *imageContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

// jpegOrientation scans marker segments, never recursively traversing EXIF IFDs
// or entering entropy-coded data. Every APP1 segment is bounded by its uint16 length.
func jpegOrientation(ctx context.Context, data []byte) (int, error) {
	for pos := 2; pos < len(data); {
		if err := ctx.Err(); err != nil {
			return 1, err
		}
		if data[pos] != 0xff {
			return 1, nil
		}
		for pos < len(data) && data[pos] == 0xff {
			if pos&4095 == 0 {
				if err := ctx.Err(); err != nil {
					return 1, err
				}
			}
			pos++
		}
		if pos >= len(data) {
			return 1, nil
		}
		marker := data[pos]
		pos++
		if marker == 0xda || marker == 0xd9 {
			return 1, nil
		}
		if marker == 0x01 || marker == 0xd8 || marker >= 0xd0 && marker <= 0xd7 {
			continue
		}
		if marker == 0 || len(data)-pos < 2 {
			return 1, nil
		}
		n := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if n < 2 || n > len(data)-pos {
			return 1, nil
		}
		if marker == 0xe1 && n >= 8 && bytes.Equal(data[pos+2:pos+8], []byte("Exif\x00\x00")) {
			if o, ok := tiffOrientation(data[pos+8 : pos+n]); ok {
				return o, nil
			}
		}
		pos += n
	}
	return 1, nil
}

func tiffOrientation(tiff []byte) (int, bool) {
	if len(tiff) < 8 {
		return 1, false
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1, false
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 1, false
	}
	offset := uint64(order.Uint32(tiff[4:8]))
	if offset < 8 || offset+2 > uint64(len(tiff)) {
		return 1, false
	}
	count := uint64(order.Uint16(tiff[offset : offset+2]))
	// Include the next-IFD pointer in the bounds check, but do not follow it:
	// orientation belongs to IFD0 and malicious linked IFD cycles are irrelevant.
	if offset+2+count*12+4 > uint64(len(tiff)) {
		return 1, false
	}
	for i := uint64(0); i < count; i++ {
		entry := tiff[offset+2+i*12 : offset+2+(i+1)*12]
		if order.Uint16(entry[:2]) != 0x112 {
			continue
		}
		// EXIF orientation is exactly one SHORT, inline (not a value offset).
		if order.Uint16(entry[2:4]) != 3 || order.Uint32(entry[4:8]) != 1 {
			return 1, false
		}
		o := int(order.Uint16(entry[8:10]))
		return o, o >= 1 && o <= 8
	}
	return 1, false
}

// imageAllocation bounds both pixel work and the four-byte backing allocation,
// using division so hostile dimensions cannot overflow before being rejected.
func imageAllocation(width, height int, maxPixels int64) error {
	if width <= 0 || height <= 0 || maxPixels <= 0 {
		return Fail(InvalidInput, "dimensions and pixel limit must be positive", nil)
	}
	maxInt := int(^uint(0) >> 1)
	if int64(width) > maxPixels/int64(height) || width > maxInt/4/height {
		return Fail(TooLarge, "image exceeds pixel or allocation limit", nil)
	}
	return nil
}

// validateImage also protects direct callers with hand-built, malformed NRGBA
// values. Subimages with a nonzero origin and a larger parent stride are valid.
func validateImage(src *image.NRGBA) error {
	if src == nil {
		return Fail(InvalidInput, "source image is nil", nil)
	}
	r := src.Rect
	maxInt := int(^uint(0) >> 1)
	if r.Max.X <= r.Min.X || r.Max.Y <= r.Min.Y ||
		(r.Min.X < 0 && r.Max.X > maxInt+r.Min.X) || (r.Min.Y < 0 && r.Max.Y > maxInt+r.Min.Y) {
		return Fail(InvalidInput, "invalid source image bounds", nil)
	}
	w, h := r.Dx(), r.Dy()
	if w > maxInt/4 || src.Stride < w*4 || len(src.Pix) < w*4 || (h-1) > (len(src.Pix)-w*4)/src.Stride {
		return Fail(InvalidInput, "invalid source image backing storage", nil)
	}
	return nil
}

// Resize implements INTER_LINEAR's half-pixel coordinate convention. This is a
// genuine four-sample bilinear filter, not x/image's approximate bilinear scaler.
func Resize(ctx context.Context, src *image.NRGBA, width, height int, maxPixels int64) (*image.NRGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateImage(src); err != nil {
		return nil, err
	}
	if err := imageAllocation(width, height, maxPixels); err != nil {
		return nil, err
	}
	out := image.NewNRGBA(image.Rect(0, 0, width, height))
	w, h := src.Rect.Dx(), src.Rect.Dy()
	for y := 0; y < height; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sy := math.Max(0, math.Min(float64(h-1), (float64(y)+.5)*float64(h)/float64(height)-.5))
		y0 := int(math.Floor(sy))
		y1 := min(y0+1, h-1)
		fy := sy - float64(y0)
		for x := 0; x < width; x++ {
			sx := math.Max(0, math.Min(float64(w-1), (float64(x)+.5)*float64(w)/float64(width)-.5))
			x0 := int(math.Floor(sx))
			x1 := min(x0+1, w-1)
			fx := sx - float64(x0)
			a, b := y0*src.Stride+4*x0, y0*src.Stride+4*x1
			c, d := y1*src.Stride+4*x0, y1*src.Stride+4*x1
			for channel := 0; channel < 4; channel++ {
				top := float64(src.Pix[a+channel])*(1-fx) + float64(src.Pix[b+channel])*fx
				bottom := float64(src.Pix[c+channel])*(1-fx) + float64(src.Pix[d+channel])*fx
				out.Pix[y*out.Stride+4*x+channel] = imageByte(top*(1-fy) + bottom*fy)
			}
		}
	}
	return out, nil
}

// CropPerspective maps TL,TR,BR,BL onto (0,0),(w,0),(w,h),(0,h), as in the
// reference OCR pipeline. In particular the destination endpoints are not w-1/h-1.
// Tall text crops are returned rotated 90 degrees counterclockwise (numpy.rot90).
func CropPerspective(ctx context.Context, src *image.NRGBA, box Box, maxPixels int64) (*image.NRGBA, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateImage(src); err != nil {
		return nil, err
	}
	w, h, matrix, err := cropTransform(src, box)
	if err != nil {
		return nil, err
	}
	if err = imageAllocation(w, h, maxPixels); err != nil {
		return nil, err
	}
	rotate := float64(h)/float64(w) >= 1.5
	ow, oh := w, h
	if rotate {
		ow, oh = h, w
	}
	out := image.NewNRGBA(image.Rect(0, 0, ow, oh))
	for y := 0; y < h; y++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		for x := 0; x < w; x++ {
			fx, fy := float64(x), float64(y)
			den := matrix[6]*fx + matrix[7]*fy + 1
			sx := (matrix[0]*fx + matrix[1]*fy + matrix[2]) / den
			sy := (matrix[3]*fx + matrix[4]*fy + matrix[5]) / den
			ox, oy := x, y
			if rotate {
				ox, oy = y, w-1-x
			}
			pixel := cubicImageSample(src, sx, sy)
			copy(out.Pix[oy*out.Stride+4*ox:], pixel[:])
		}
	}
	return out, nil
}

func cropTransform(src *image.NRGBA, box Box) (int, int, [8]float64, error) {
	var matrix [8]float64
	fail := func() (int, int, [8]float64, error) {
		return 0, 0, matrix, Fail(InvalidInput, "crop must be a finite, bounded convex TL/TR/BR/BL box", nil)
	}
	// An enclosing rectangle of merged in-frame boxes can extend past an edge.
	// Permit bounded BORDER_REPLICATE sampling without accepting arbitrary far
	// coordinates; the image diagonal bounds that geometric overshoot.
	margin := math.Hypot(float64(src.Bounds().Dx()), float64(src.Bounds().Dy()))
	for _, p := range box {
		if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsInf(p[0], 0) || math.IsInf(p[1], 0) ||
			p[0] < float64(src.Rect.Min.X)-margin || p[0] > float64(src.Rect.Max.X)+margin || p[1] < float64(src.Rect.Min.Y)-margin || p[1] > float64(src.Rect.Max.Y)+margin {
			return fail()
		}
	}
	// Use local coordinates, so all raster operations handle nonzero-origin subimages.
	for i := range box {
		box[i][0] -= float64(src.Rect.Min.X)
		box[i][1] -= float64(src.Rect.Min.Y)
	}
	var lengths [4]float64
	for i := range box {
		a, b, c := box[i], box[(i+1)%4], box[(i+2)%4]
		dx, dy, ex, ey := b[0]-a[0], b[1]-a[1], c[0]-b[0], c[1]-b[1]
		lengths[i] = math.Hypot(dx, dy)
		// Reject bowties, concavity, repeated points, and nearly collinear corners.
		if dx*ey-dy*ex <= 1e-10*lengths[i]*math.Hypot(ex, ey) {
			return fail()
		}
	}
	wf, hf := math.Max(lengths[0], lengths[2]), math.Max(lengths[1], lengths[3])
	if wf < 1 || hf < 1 || wf >= float64(int(^uint(0)>>1)) || hf >= float64(int(^uint(0)>>1)) {
		return fail()
	}
	w, h := int(wf), int(hf)
	p0, p1, p2, p3 := box[0], box[1], box[2], box[3]
	dx1, dx2, dx3 := p1[0]-p2[0], p3[0]-p2[0], p0[0]-p1[0]+p2[0]-p3[0]
	dy1, dy2, dy3 := p1[1]-p2[1], p3[1]-p2[1], p0[1]-p1[1]+p2[1]-p3[1]
	// Solve the unit-square-to-quad denominator 1+g*u+j*v, then scale
	// u=x/w and v=y/h to get the destination-pixel-to-source homography.
	g, j := 0.0, 0.0
	if dx3 != 0 || dy3 != 0 {
		den := dx1*dy2 - dx2*dy1
		if den == 0 {
			return fail()
		}
		g, j = (dx3*dy2-dx2*dy3)/den, (dx1*dy3-dx3*dy1)/den
	}
	// A convex projective image must not cross the homography's horizon.
	if 1+g <= 1e-10 || 1+j <= 1e-10 || 1+g+j <= 1e-10 {
		return fail()
	}
	matrix = [8]float64{
		(p1[0] - p0[0] + g*p1[0]) / float64(w), (p3[0] - p0[0] + j*p3[0]) / float64(h), p0[0],
		(p1[1] - p0[1] + g*p1[1]) / float64(w), (p3[1] - p0[1] + j*p3[1]) / float64(h), p0[1],
		g / float64(w), j / float64(h),
	}
	for _, v := range matrix {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fail()
		}
	}
	return w, h, matrix, nil
}

func imageByte(v float64) uint8 { return uint8(math.Max(0, math.Min(255, math.Floor(v+.5)))) }

// OpenCV warpPerspective quantizes source coordinates to a 1/32 pixel table.
// A=-.75 gives its INTER_CUBIC kernel; clamping each tap gives BORDER_REPLICATE.
func cubicImageSample(src *image.NRGBA, x, y float64) [4]uint8 {
	x = math.RoundToEven(x*32) / 32
	y = math.RoundToEven(y*32) / 32
	ix, iy := int(math.Floor(x)), int(math.Floor(y))
	wx, wy := imageCubicWeights(x-float64(ix)), imageCubicWeights(y-float64(iy))
	var sums [4]float64
	for row := 0; row < 4; row++ {
		sy := max(0, min(src.Rect.Dy()-1, iy+row-1))
		for col := 0; col < 4; col++ {
			sx := max(0, min(src.Rect.Dx()-1, ix+col-1))
			i := sy*src.Stride + 4*sx
			weight := wy[row] * wx[col]
			for c := 0; c < 4; c++ {
				sums[c] += float64(src.Pix[i+c]) * weight
			}
		}
	}
	return [4]uint8{imageByte(sums[0]), imageByte(sums[1]), imageByte(sums[2]), imageByte(sums[3])}
}

func imageCubicWeights(t float64) [4]float64 {
	const a = -.75
	u := 1 - t
	w0 := a * t * u * u
	w1 := (a+2)*t*t*t - (a+3)*t*t + 1
	w2 := (a+2)*u*u*u - (a+3)*u*u + 1
	return [4]float64{w0, w1, w2, 1 - w0 - w1 - w2}
}
