package document

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func requireImageKind(t *testing.T, err error, want Kind) {
	t.Helper()
	var domain *Error
	if !errors.As(err, &domain) || domain.Kind != want {
		t.Fatalf("error = %v, want domain kind %s", err, want)
	}
}

func encodeTestPNG(t *testing.T, src image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, src); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func testGradient(w, h int) *image.NRGBA {
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			im.SetNRGBA(x, y, color.NRGBA{uint8(x*17 + y*3), uint8(y*19 + x*2), uint8(x*7 + y*11), 255})
		}
	}
	return im
}

func TestDecodeImageFailuresAndHeaderLimit(t *testing.T) {
	valid := encodeTestPNG(t, testGradient(2, 3))
	huge := append([]byte(nil), valid...)
	// Keep the header representable by the PNG decoder even on 32-bit Go.
	binary.BigEndian.PutUint32(huge[16:20], 16000)
	binary.BigEndian.PutUint32(huge[20:24], 16000)
	binary.BigEndian.PutUint32(huge[29:33], crc32.ChecksumIEEE(huge[12:29]))
	// A valid IHDR and no image data must hit the pixel limit, not full decoding.
	huge = huge[:33]
	for _, tc := range []struct {
		name  string
		data  []byte
		limit int64
		kind  Kind
	}{
		{"empty", nil, 100, InvalidInput},
		{"pdf", []byte("%PDF-1.7\n"), 100, Unsupported},
		{"gif", []byte("GIF89a"), 100, Unsupported},
		{"unknown", []byte("not an image"), 100, Unsupported},
		{"png truncated", valid[:20], 100, Unprocessable},
		{"jpeg truncated", []byte{0xff, 0xd8, 0xff, 0xe1}, 100, Unprocessable},
		{"png oversized before decode", huge, 100, TooLarge},
		{"pixel limit", valid, 5, TooLarge},
		{"invalid limit", valid, 0, InvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := DecodeImage(context.Background(), tc.data, tc.limit)
			if got != nil {
				t.Fatal("failure returned an image")
			}
			requireImageKind(t, err, tc.kind)
		})
	}
	if _, err := DecodeImage(context.Background(), valid, 6); err != nil {
		t.Fatal(err)
	}
}

func TestDecodeImageStraightAlphaWhite(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 5, 1))
	values := []color.NRGBA{{20, 100, 200, 128}, {90, 10, 50, 0}, {10, 20, 30, 255}, {120, 120, 120, 64}, {254, 1, 127, 1}}
	for x, c := range values {
		src.SetNRGBA(x, 0, c)
	}
	got, err := DecodeImage(context.Background(), encodeTestPNG(t, src), 5)
	if err != nil {
		t.Fatal(err)
	}
	for x, c := range values {
		blend := func(v uint8) uint8 { return uint8((int(v)*int(c.A) + 255*(255-int(c.A)) + 127) / 255) }
		want := color.NRGBA{blend(c.R), blend(c.G), blend(c.B), 255}
		if p := got.NRGBAAt(x, 0); p != want {
			t.Errorf("pixel %d = %v, want %v", x, p, want)
		}
	}
}

func TestDecodeImage16BitAlphaPreservesPrecision(t *testing.T) {
	src := image.NewNRGBA64(image.Rect(0, 0, 1, 1))
	src.SetNRGBA64(0, 0, color.NRGBA64{R: 0x80ff, G: 0x0101, B: 0xffff, A: 0x8000})
	got, err := DecodeImage(context.Background(), encodeTestPNG(t, src), 1)
	if err != nil {
		t.Fatal(err)
	}
	if p := got.NRGBAAt(0, 0); p != (color.NRGBA{192, 128, 255, 255}) {
		t.Fatalf("16-bit alpha composite = %v", p)
	}
}

func orientationAPP1(order binary.ByteOrder, orientation uint16) []byte {
	tiff := make([]byte, 26)
	if order == binary.LittleEndian {
		copy(tiff, "II")
	} else {
		copy(tiff, "MM")
	}
	order.PutUint16(tiff[2:4], 42)
	order.PutUint32(tiff[4:8], 8)
	order.PutUint16(tiff[8:10], 1)
	order.PutUint16(tiff[10:12], 0x112)
	order.PutUint16(tiff[12:14], 3)
	order.PutUint32(tiff[14:18], 1)
	order.PutUint16(tiff[18:20], orientation)
	return append([]byte("Exif\x00\x00"), tiff...)
}

func injectAPP1(jpg, payload []byte) []byte {
	segment := []byte{0xff, 0xe1, byte((len(payload) + 2) >> 8), byte(len(payload) + 2)}
	out := append([]byte(nil), jpg[:2]...)
	out = append(out, segment...)
	out = append(out, payload...)
	return append(out, jpg[2:]...)
}

func smallJPEG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, testGradient(2, 3), &jpeg.Options{Quality: 100}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDecodeImageAllEXIFOrientations(t *testing.T) {
	jpg := smallJPEG(t)
	plain, err := DecodeImage(context.Background(), jpg, 6)
	if err != nil {
		t.Fatal(err)
	}
	// Indices in the unrotated 2-by-3 raster, independently specified for all 8 transforms.
	indices := [][]int{{0, 1, 2, 3, 4, 5}, {1, 0, 3, 2, 5, 4}, {5, 4, 3, 2, 1, 0}, {4, 5, 2, 3, 0, 1}, {0, 2, 4, 1, 3, 5}, {4, 2, 0, 5, 3, 1}, {5, 3, 1, 4, 2, 0}, {1, 3, 5, 0, 2, 4}}
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for o := 1; o <= 8; o++ {
			t.Run(order.String()+string(rune('0'+o)), func(t *testing.T) {
				data := injectAPP1(jpg, orientationAPP1(order, uint16(o)))
				got, err := DecodeImage(context.Background(), data, 6)
				if err != nil {
					t.Fatal(err)
				}
				w, h := 2, 3
				if o >= 5 {
					w, h = h, w
				}
				if got.Bounds() != image.Rect(0, 0, w, h) {
					t.Fatalf("bounds = %v", got.Bounds())
				}
				for i, index := range indices[o-1] {
					if p, want := got.NRGBAAt(i%w, i/w), plain.NRGBAAt(index%2, index/2); p != want {
						t.Errorf("pixel %d = %v, want %v", i, p, want)
					}
				}
				_, err = DecodeImage(context.Background(), data, 5)
				requireImageKind(t, err, TooLarge)
			})
		}
	}
}

func TestDecodeImageMalformedEXIFIsIgnored(t *testing.T) {
	jpg := smallJPEG(t)
	valid := orientationAPP1(binary.LittleEndian, 6)
	var payloads [][]byte
	for n := 0; n < len(valid); n++ {
		payloads = append(payloads, append([]byte(nil), valid[:n]...))
	}
	for _, change := range []struct {
		offset int
		value  []byte
	}{
		{6, []byte("ZZ")}, {8, []byte{0, 0}}, {10, []byte{0xff, 0xff, 0xff, 0xff}},
		{14, []byte{0xff, 0xff}}, {18, []byte{4, 0}}, {20, []byte{0xff, 0xff, 0xff, 0xff}},
		{24, []byte{9, 0}}, {24, []byte{0, 0}},
	} {
		p := append([]byte(nil), valid...)
		copy(p[change.offset:], change.value)
		payloads = append(payloads, p)
	}
	for i, p := range payloads {
		got, err := DecodeImage(context.Background(), injectAPP1(jpg, p), 6)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		if got.Bounds() != image.Rect(0, 0, 2, 3) {
			t.Errorf("case %d accepted malformed EXIF", i)
		}
	}
}

func TestDecodeImageJPEGHeaderLimitAndCorruption(t *testing.T) {
	jpg := smallJPEG(t)
	huge := append([]byte(nil), jpg...)
	sof := bytes.Index(huge, []byte{0xff, 0xc0})
	if sof < 0 {
		t.Fatal("synthetic JPEG has no baseline SOF")
	}
	binary.BigEndian.PutUint16(huge[sof+5:sof+7], 65535)
	binary.BigEndian.PutUint16(huge[sof+7:sof+9], 65535)
	// Stop at an empty SOS: DecodeConfig can read dimensions but full Decode cannot succeed.
	huge = huge[:sof+2+int(binary.BigEndian.Uint16(huge[sof+2:sof+4]))]
	huge = append(huge, 0xff, 0xda, 0, 2)
	_, err := DecodeImage(context.Background(), huge, 100)
	requireImageKind(t, err, TooLarge)
	for _, length := range []uint16{0, 1, 65535} {
		corrupt := []byte{0xff, 0xd8, 0xff, 0xe1, byte(length >> 8), byte(length), 0xff, 0xd9}
		_, err = DecodeImage(context.Background(), corrupt, 100)
		requireImageKind(t, err, Unprocessable)
	}
	// These have valid dimensions, but their pixel streams are truncated.
	sos := bytes.Index(jpg, []byte{0xff, 0xda})
	if sos < 0 {
		t.Fatal("synthetic JPEG has no SOS")
	}
	_, err = DecodeImage(context.Background(), jpg[:sos+2+int(binary.BigEndian.Uint16(jpg[sos+2:sos+4]))], 100)
	requireImageKind(t, err, Unprocessable)
	pngData := encodeTestPNG(t, testGradient(2, 3))
	_, err = DecodeImage(context.Background(), pngData[:33], 100)
	requireImageKind(t, err, Unprocessable)
}

func TestDecodeImageEXIFSegmentAndIFDBounds(t *testing.T) {
	jpg := smallJPEG(t)
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		payload := orientationAPP1(order, 6)
		// Cyclic next-IFD pointers must not be followed, even on valid metadata.
		order.PutUint32(payload[len(payload)-4:], 8)
		got, err := DecodeImage(context.Background(), injectAPP1(jpg, payload), 6)
		if err != nil || got.Bounds() != image.Rect(0, 0, 3, 2) {
			t.Fatalf("cyclic next IFD: %v", err)
		}
		// A non-default, in-bounds IFD0 offset is valid.
		relocated := append(append(append([]byte(nil), payload[:14]...), make([]byte, 16)...), payload[14:]...)
		order.PutUint32(relocated[10:14], 24)
		got, err = DecodeImage(context.Background(), injectAPP1(jpg, relocated), 6)
		if err != nil || got.Bounds() != image.Rect(0, 0, 3, 2) {
			t.Fatalf("relocated IFD: %v", err)
		}
		// An unrelated or malformed APP1 must not hide a later valid EXIF segment.
		data := injectAPP1(injectAPP1(jpg, payload), []byte("Exif\x00\x00broken"))
		got, err = DecodeImage(context.Background(), data, 6)
		if err != nil || got.Bounds() != image.Rect(0, 0, 3, 2) {
			t.Fatalf("second APP1: %v", err)
		}
	}
}

func TestDecodeImageFixedFixtures(t *testing.T) {
	for _, name := range []string{"classroom.jpg", "exif_orientation.jpg", "transparent.png", "grayscale.png", "light_contrast.png"} {
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "document", "images", name))
			if err != nil {
				t.Fatal(err)
			}
			raw, _, err := image.Decode(bytes.NewReader(data))
			if err != nil {
				t.Fatal(err)
			}
			got, err := DecodeImage(context.Background(), data, 25000000)
			if err != nil {
				t.Fatal(err)
			}
			w, h := raw.Bounds().Dx(), raw.Bounds().Dy()
			if name == "exif_orientation.jpg" {
				w, h = h, w
			}
			if got.Bounds() != image.Rect(0, 0, w, h) {
				t.Fatalf("bounds = %v, want %dx%d", got.Bounds(), w, h)
			}
			for i := 3; i < len(got.Pix); i += 4 {
				if got.Pix[i] != 255 {
					t.Fatal("output is not opaque")
				}
			}
			if name == "transparent.png" && got.NRGBAAt(0, 0) != (color.NRGBA{255, 255, 255, 255}) {
				t.Fatal("transparent background is not white")
			}
			for y := 0; y < h; y++ {
				for x := 0; x < w; x++ {
					sx, sy := x, y
					if name == "exif_orientation.jpg" {
						sx, sy = y, raw.Bounds().Dy()-1-x
					}
					c := color.NRGBAModel.Convert(raw.At(sx, sy)).(color.NRGBA)
					blend := func(v uint8) uint8 { return uint8((int(v)*int(c.A) + 255*(255-int(c.A)) + 127) / 255) }
					want := color.NRGBA{blend(c.R), blend(c.G), blend(c.B), 255}
					if p := got.NRGBAAt(x, y); p != want {
						t.Fatalf("fixture pixel (%d,%d)=%v, want %v", x, y, p, want)
					}
				}
			}
		})
	}
}

func TestResizeHalfPixelLinear(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	for i, v := range []uint8{0, 64, 128, 192} {
		src.SetNRGBA(i%2, i/2, color.NRGBA{v, v, v, 255})
	}
	got, err := Resize(context.Background(), src, 4, 4, 16)
	if err != nil {
		t.Fatal(err)
	}
	want := []uint8{0, 16, 48, 64, 32, 48, 80, 96, 96, 112, 144, 160, 128, 144, 176, 192}
	for i, v := range want {
		if p := got.NRGBAAt(i%4, i/4); p != (color.NRGBA{v, v, v, 255}) {
			t.Errorf("pixel %d = %v, want %d", i, p, v)
		}
	}
	one, err := Resize(context.Background(), src, 1, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if one.NRGBAAt(0, 0).R != 96 {
		t.Fatalf("downsample = %v", one.NRGBAAt(0, 0))
	}
	// Subimages have a nonzero origin and padded stride; helpers must not mutate them.
	parent := testGradient(8, 8)
	sub := parent.SubImage(image.Rect(2, 3, 6, 5)).(*image.NRGBA)
	before := append([]byte(nil), parent.Pix...)
	copyImage, err := Resize(context.Background(), sub, 4, 2, 8)
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			if copyImage.NRGBAAt(x, y) != sub.NRGBAAt(x+2, y+3) {
				t.Fatal("subimage mapping")
			}
		}
	}
	if !bytes.Equal(before, parent.Pix) {
		t.Fatal("resize mutated source")
	}
}

func TestResizeValidation(t *testing.T) {
	src := testGradient(2, 2)
	for _, tc := range []struct {
		name  string
		src   *image.NRGBA
		w, h  int
		limit int64
		kind  Kind
	}{
		{"nil", nil, 1, 1, 10, InvalidInput}, {"empty", &image.NRGBA{}, 1, 1, 10, InvalidInput},
		{"bad backing", &image.NRGBA{Rect: image.Rect(0, 0, 2, 2), Stride: 8, Pix: []byte{1}}, 1, 1, 10, InvalidInput},
		{"zero", src, 0, 1, 10, InvalidInput}, {"negative", src, 1, -1, 10, InvalidInput},
		{"over budget", src, 11, 1, 10, TooLarge}, {"overflow", src, int(^uint(0) >> 1), 2, math.MaxInt64, TooLarge},
		{"invalid limit", src, 1, 1, -1, InvalidInput},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Resize(context.Background(), tc.src, tc.w, tc.h, tc.limit)
			if got != nil {
				t.Fatal("failure image")
			}
			requireImageKind(t, err, tc.kind)
		})
	}
}

func TestCropPerspectiveRectangleAndRotation(t *testing.T) {
	src := testGradient(10, 10)
	box := Box{{2, 2}, {8, 2}, {8, 6}, {2, 6}}
	got, err := CropPerspective(context.Background(), src, box, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != image.Rect(0, 0, 6, 4) {
		t.Fatal(got.Bounds())
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 6; x++ {
			if got.NRGBAAt(x, y) != src.NRGBAAt(x+2, y+2) {
				t.Fatalf("pixel %d,%d: %v", x, y, got.NRGBAAt(x, y))
			}
		}
	}
	// Exact 1.5 aspect ratio rotates CCW, matching numpy.rot90, not clockwise.
	got, err = CropPerspective(context.Background(), src, Box{{2, 1}, {6, 1}, {6, 7}, {2, 7}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != image.Rect(0, 0, 6, 4) {
		t.Fatal(got.Bounds())
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 6; x++ {
			if got.NRGBAAt(x, y) != src.NRGBAAt(5-y, 1+x) {
				t.Fatalf("rotated pixel %d,%d", x, y)
			}
		}
	}
	parent := testGradient(14, 14)
	sub := parent.SubImage(image.Rect(3, 4, 13, 14)).(*image.NRGBA)
	before := append([]byte(nil), parent.Pix...)
	got, err = CropPerspective(context.Background(), sub, Box{{5, 6}, {11, 6}, {11, 10}, {5, 10}}, 24)
	if err != nil {
		t.Fatal(err)
	}
	for y := 0; y < 4; y++ {
		for x := 0; x < 6; x++ {
			if got.NRGBAAt(x, y) != parent.NRGBAAt(x+5, y+6) {
				t.Fatalf("subimage crop (%d,%d)", x, y)
			}
		}
	}
	if !bytes.Equal(before, parent.Pix) {
		t.Fatal("crop mutated source")
	}
}

func TestCropPerspectiveSlantedAndCubic(t *testing.T) {
	src := testGradient(12, 10)
	// A parallelogram gives src(x,y)=(1+x+y/4,1+y). Maximum edge lengths floor to 6,4.
	got, err := CropPerspective(context.Background(), src, Box{{1, 1}, {7, 1}, {8, 5}, {2, 5}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != image.Rect(0, 0, 6, 4) {
		t.Fatal(got.Bounds())
	}
	for _, p := range []struct {
		x, y    int
		r, g, b uint8
	}{{0, 0, 20, 21, 18}, {2, 0, 54, 25, 32}, {0, 2, 35, 60, 44}, {3, 2, 86, 66, 65}} {
		if v := got.NRGBAAt(p.x, p.y); v != (color.NRGBA{p.r, p.g, p.b, 255}) {
			t.Errorf("slanted (%d,%d)=%v, want %d,%d,%d", p.x, p.y, v, p.r, p.g, p.b)
		}
	}
	// At x=1/2 cubic A=-.75 uses [-.09375,.59375,.59375,-.09375].
	line := image.NewNRGBA(image.Rect(0, 0, 5, 2))
	for y := 0; y < 2; y++ {
		for x, v := range []uint8{0, 100, 0, 0, 0} {
			line.SetNRGBA(x, y, color.NRGBA{v, v, v, 255})
		}
	}
	got, err = CropPerspective(context.Background(), line, Box{{.5, 0}, {4.5, 0}, {4.5, 1}, {.5, 1}}, 10)
	if err != nil {
		t.Fatal(err)
	}
	for x, want := range []uint8{59, 59, 0, 0} {
		if v := got.NRGBAAt(x, 0).R; v != want {
			t.Errorf("cubic pixel %d = %d, want %d", x, v, want)
		}
	}
}

func TestCropPerspectiveProjectiveCornersAndReplicate(t *testing.T) {
	src := testGradient(12, 10)
	// Symmetric trapezoid: the top center and left/right interior are analytically known.
	got, err := CropPerspective(context.Background(), src, Box{{2, 1}, {10, 1}, {8, 5}, {4, 5}}, 100)
	if err != nil {
		t.Fatal(err)
	}
	if got.Bounds() != image.Rect(0, 0, 8, 4) {
		t.Fatal(got.Bounds())
	}
	if got.NRGBAAt(0, 0) != src.NRGBAAt(2, 1) || got.NRGBAAt(4, 0) != src.NRGBAAt(6, 1) {
		t.Fatal("projective top edge")
	}
	// y=2 maps to source y=11/3, center x stays 6. Fraction is quantized to 21/32.
	if v := got.NRGBAAt(4, 2); v != (color.NRGBA{113, 81, 82, 255}) {
		t.Errorf("projective interior = %v", v)
	}
	got, err = CropPerspective(context.Background(), src, Box{{0, 0}, {12, 0}, {12, 9}, {0, 9}}, 108)
	if err != nil {
		t.Fatal(err)
	}
	if got.NRGBAAt(0, 0) != src.NRGBAAt(0, 0) || got.NRGBAAt(11, 8) != src.NRGBAAt(11, 8) {
		t.Fatal("border replicate identity")
	}
	// A cubic tap extends past the left/top edge even though the box itself is in bounds.
	line := image.NewNRGBA(image.Rect(0, 0, 5, 2))
	for y := 0; y < 2; y++ {
		for x, v := range []uint8{100, 0, 0, 0, 0} {
			line.SetNRGBA(x, y, color.NRGBA{v, v, v, 255})
		}
	}
	got, err = CropPerspective(context.Background(), line, Box{{.25, 0}, {4.25, 0}, {4.25, 1}, {.25, 1}}, 4)
	if err != nil {
		t.Fatal(err)
	}
	// Kernel taps at -1 and 0 both sample 100: (-.10546875+.87890625)*100.
	if v := got.NRGBAAt(0, 0); v != (color.NRGBA{77, 77, 77, 255}) {
		t.Fatalf("fractional replicate = %v", v)
	}
}

func TestCropPerspectiveWarpQuantizesToOneThirtySecond(t *testing.T) {
	src := testGradient(8, 4)
	var results []*image.NRGBA
	for _, offset := range []float64{.240, .250} {
		got, err := CropPerspective(context.Background(), src, Box{{offset, 0}, {4 + offset, 0}, {4 + offset, 1}, {offset, 1}}, 4)
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, got)
	}
	if !bytes.Equal(results[0].Pix, results[1].Pix) {
		t.Fatal("coordinates in same 1/32-pixel bin differ")
	}
}

func FuzzImageEXIFBounds(f *testing.F) {
	f.Add(orientationAPP1(binary.LittleEndian, 6))
	f.Add(orientationAPP1(binary.BigEndian, 8))
	f.Add([]byte("Exif\x00\x00II\x2a\x00\xff\xff\xff\xff"))
	f.Add([]byte{0xff, 0xff, 0xff, 0xe1, 0, 0})
	f.Fuzz(func(t *testing.T, payload []byte) {
		if len(payload) > 65533 {
			t.Skip()
		}
		// Arbitrary APP1/TIFF lengths, offsets, counts, and next-IFD links must never panic.
		if len(payload) >= 6 {
			if o, ok := tiffOrientation(payload[6:]); ok && (o < 1 || o > 8) {
				t.Fatalf("invalid orientation %d", o)
			}
		}
		data := injectAPP1([]byte{0xff, 0xd8, 0xff, 0xd9}, payload)
		if _, err := jpegOrientation(context.Background(), data); err != nil {
			t.Fatal(err)
		}
		_, err := DecodeImage(context.Background(), data, 256)
		requireImageKind(t, err, Unprocessable)
	})
}

func TestCropPerspectiveValidation(t *testing.T) {
	src := testGradient(10, 10)
	for _, box := range []Box{
		{}, {{1, 1}, {1, 1}, {4, 4}, {1, 4}}, {{1, 1}, {4, 4}, {4, 1}, {1, 4}},
		{{1, 1}, {4, 1}, {2, 2}, {1, 4}}, {{-1000, 0}, {4, 0}, {4, 4}, {0, 4}},
		{{0, 0}, {1000, 0}, {1000, 4}, {0, 4}}, {{0, 0}, {math.Inf(1), 0}, {4, 4}, {0, 4}},
		{{math.NaN(), 0}, {4, 0}, {4, 4}, {0, 4}}, {{0, 0}, {.1, 0}, {.1, .1}, {0, .1}},
	} {
		got, err := CropPerspective(context.Background(), src, box, 100)
		if got != nil {
			t.Fatal("failure returned image")
		}
		requireImageKind(t, err, InvalidInput)
	}
	_, err := CropPerspective(context.Background(), src, Box{{0, 0}, {10, 0}, {10, 10}, {0, 10}}, 99)
	requireImageKind(t, err, TooLarge)
	_, err = CropPerspective(context.Background(), nil, Box{}, 100)
	requireImageKind(t, err, InvalidInput)
}

// Err switches deterministically after enough checkpoints, without timing-sensitive goroutines.
type imageRowCancel struct {
	context.Context
	calls, after int
}

func (c *imageRowCancel) Err() error {
	c.calls++
	if c.calls >= c.after {
		return context.Canceled
	}
	return nil
}

func TestImageHelpersCancellation(t *testing.T) {
	src := testGradient(10, 10)
	data := encodeTestPNG(t, src)
	box := Box{{0, 0}, {10, 0}, {10, 10}, {0, 10}}
	for _, op := range []struct {
		name string
		fn   func(context.Context) (*image.NRGBA, error)
	}{
		{"decode", func(ctx context.Context) (*image.NRGBA, error) { return DecodeImage(ctx, data, 100) }},
		{"resize", func(ctx context.Context) (*image.NRGBA, error) { return Resize(ctx, src, 10, 10, 100) }},
		{"crop", func(ctx context.Context) (*image.NRGBA, error) { return CropPerspective(ctx, src, box, 100) }},
	} {
		t.Run(op.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			got, err := op.fn(ctx)
			if got != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled: %v %v", got, err)
			}
			got, err = op.fn(&imageRowCancel{Context: context.Background(), after: 4})
			if got != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("row cancellation: %v %v", got, err)
			}
			counter := &imageRowCancel{Context: context.Background(), after: int(^uint(0) >> 1)}
			if _, err = op.fn(counter); err != nil {
				t.Fatal(err)
			}
			// Re-run until the penultimate output row, after all decoder I/O checkpoints.
			got, err = op.fn(&imageRowCancel{Context: context.Background(), after: counter.calls - 1})
			if got != nil || !errors.Is(err, context.Canceled) {
				t.Fatalf("late row cancellation: %v %v", got, err)
			}
			expired, cancelDeadline := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			defer cancelDeadline()
			got, err = op.fn(expired)
			if got != nil || !errors.Is(err, context.DeadlineExceeded) || KindOf(err) != Timeout {
				t.Fatalf("deadline: %v %v", got, err)
			}
		})
	}
}
