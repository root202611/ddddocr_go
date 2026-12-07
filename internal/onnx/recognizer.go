package onnx

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/image/draw"
	ort "github.com/yalue/onnxruntime_go"
)

type Recognizer struct {
	mu sync.Mutex

	inputName  string
	outputName string
	inH        int
	inC        int
	charset    []string
	blankIndex int64

	session *ort.DynamicAdvancedSession
}

func NewRecognizer(modelPath, charsetPath, ortLib string) (*Recognizer, error) {
	if _, err := os.Stat(modelPath); err != nil {
		return nil, fmt.Errorf("model not found: %w", err)
	}
	if ortLib == "" {
		if _, err := os.Stat("onnxruntime.dll"); err == nil {
			absDLL, absErr := filepath.Abs("onnxruntime.dll")
			if absErr == nil {
				ortLib = absDLL
			}
		}
	}
	if ortLib != "" && !filepath.IsAbs(ortLib) {
		if absPath, err := filepath.Abs(ortLib); err == nil {
			ortLib = absPath
		}
	}
	if ortLib != "" {
		ort.SetSharedLibraryPath(ortLib)
	}
	if err := ort.InitializeEnvironment(); err != nil {
		return nil, fmt.Errorf("init onnx runtime: %w (hint: set ORT_LIB_PATH to a 1.25.x onnxruntime.dll)", err)
	}

	inputs, outputs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		_ = ort.DestroyEnvironment()
		return nil, fmt.Errorf("inspect model io: %w", err)
	}
	if len(inputs) == 0 || len(outputs) == 0 {
		_ = ort.DestroyEnvironment()
		return nil, fmt.Errorf("invalid model io info")
	}

	sess, err := ort.NewDynamicAdvancedSession(modelPath, []string{inputs[0].Name}, []string{outputs[0].Name}, nil)
	if err != nil {
		_ = ort.DestroyEnvironment()
		return nil, fmt.Errorf("create session: %w", err)
	}

	inDims := normalizeDims(inputs[0].Dimensions)
	if len(inDims) != 4 {
		sess.Destroy()
		_ = ort.DestroyEnvironment()
		return nil, fmt.Errorf("unsupported input dims: %v", inDims)
	}

	charset, err := loadCharset(charsetPath)
	if err != nil {
		sess.Destroy()
		_ = ort.DestroyEnvironment()
		return nil, fmt.Errorf("load charset failed: %w", err)
	}

	return &Recognizer{
		inputName:  inputs[0].Name,
		outputName: outputs[0].Name,
		inH:        int(inDims[2]),
		inC:        int(inDims[1]),
		charset:    charset,
		blankIndex: 0,
		session:    sess,
	}, nil
}

func (r *Recognizer) Recognize(_ context.Context, imageBytes []byte, probability bool, charsets string, pngFix bool) (string, []float32, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	img, _, err := image.Decode(bytes.NewReader(imageBytes))
	if err != nil {
		return "", nil, fmt.Errorf("decode image: %w", err)
	}
	inputData, inW := preprocess(img, r.inH, r.inC, pngFix)
	inTensor, err := ort.NewTensor(ort.NewShape(1, int64(r.inC), int64(r.inH), int64(inW)), inputData)
	if err != nil {
		return "", nil, fmt.Errorf("build input tensor: %w", err)
	}
	defer inTensor.Destroy()

	// ddddocr common_old/common output is [1, seqlen] int64, where seqlen = ceil(image_width / 8).
	seqLen := int64((inW + 7) / 8)
	outTensor, err := ort.NewEmptyTensor[int64](ort.NewShape(1, seqLen))
	if err != nil {
		return "", nil, fmt.Errorf("build output tensor: %w", err)
	}
	defer outTensor.Destroy()

	if err := r.session.Run([]ort.Value{inTensor}, []ort.Value{outTensor}); err != nil {
		return "", nil, fmt.Errorf("run session: %w", err)
	}

	chars := r.charset
	if charsets != "" {
		chars = splitCharsetString(charsets)
	}
	text := decodeIndexes(outTensor.GetData(), chars, r.blankIndex)
	var probs []float32
	if !probability {
		probs = nil
	}
	return text, probs, nil
}

func (r *Recognizer) Close() error {
	if r.session != nil {
		_ = r.session.Destroy()
	}
	return ort.DestroyEnvironment()
}

func normalizeDims(s ort.Shape) []int64 {
	dims := make([]int64, len(s))
	for i := range s {
		dims[i] = s[i]
	}
	return dims
}

func preprocess(src image.Image, h, c int, pngFix bool) ([]float32, int) {
	srcW := src.Bounds().Dx()
	srcH := src.Bounds().Dy()
	if srcW <= 0 || srcH <= 0 {
		srcW, srcH = h, h
	}
	w := int(math.Ceil(float64(srcW) * float64(h) / float64(srcH)))
	if w < 8 {
		w = 8
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, src.Bounds(), draw.Over, nil)
	data := make([]float32, c*w*h)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			rv, gv, bv, av := dst.At(x, y).RGBA()
			rf := float32(rv>>8) / 255.0
			gf := float32(gv>>8) / 255.0
			bf := float32(bv>>8) / 255.0
			if pngFix {
				af := float32(av>>8) / 255.0
				// Match legacy behavior intent: blend transparent pixels onto white background.
				rf = rf*af + (1.0-af)
				gf = gf*af + (1.0-af)
				bf = bf*af + (1.0-af)
			}
			idx := y*w + x
			if c == 1 {
				gray := 0.299*rf + 0.587*gf + 0.114*bf
				// Align with Python ddddocr: image/255 then (x-0.5)/0.5
				data[idx] = (gray - 0.5) / 0.5
				continue
			}
			if c >= 3 {
				data[0*w*h+idx] = rf
				data[1*w*h+idx] = gf
				data[2*w*h+idx] = bf
			}
		}
	}
	return data, w
}

func decodeIndexes(indexes []int64, charset []string, blankIndex int64) string {
	out := make([]string, 0, len(indexes))
	prev := int64(-1)
	for _, idx := range indexes {
		if idx == blankIndex || idx == prev {
			prev = idx
			continue
		}
		charIdx := int(idx)
		if charIdx >= 0 && charIdx < len(charset) {
			out = append(out, charset[charIdx])
		}
		prev = idx
	}
	return joinStrings(out)
}

type charsetFile struct {
	Charset []string `json:"charset"`
}

func loadCharset(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var c charsetFile
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if len(c.Charset) == 0 {
		return nil, fmt.Errorf("empty charset")
	}
	return c.Charset, nil
}

func splitCharsetString(s string) []string {
	out := make([]string, 0, len(s))
	for _, r := range s {
		out = append(out, string(r))
	}
	return out
}

func joinStrings(parts []string) string {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	b := make([]byte, 0, n)
	for _, p := range parts {
		b = append(b, p...)
	}
	return string(b)
}
