package onnx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"io"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	ort "github.com/yalue/onnxruntime_go"
	"ocr_api/internal/document"
)

const maxDocumentTensorElements int64 = 32 * 1024 * 1024
const documentClasses = 18385

func boundedDocumentBox(box document.Box, width, height int) (document.Box, error) {
	if width <= 0 || height <= 0 {
		return document.Box{}, fmt.Errorf("invalid output frame dimensions")
	}
	for i, point := range box {
		if math.IsNaN(point[0]) || math.IsNaN(point[1]) || math.IsInf(point[0], 0) || math.IsInf(point[1], 0) {
			return document.Box{}, fmt.Errorf("nonfinite output coordinates")
		}
		box[i] = document.Point{min(float64(width), max(0, point[0])), min(float64(height), max(0, point[1]))}
	}
	return box, nil
}

type DocumentRecognizer struct {
	mu         sync.RWMutex
	detector   *Session
	recognizer *Session
	characters []string
	maxPixels  int64
	closed     bool
}

func NewDocumentRecognizer(runtime *Runtime, detPath, recPath, keysPath string, maxPixels int64) (*DocumentRecognizer, error) {
	if runtime == nil {
		return nil, fmt.Errorf("document OCR requires an owned runtime")
	}
	if maxPixels <= 0 || maxPixels > 25000000 {
		return nil, fmt.Errorf("invalid document pixel limit")
	}
	for _, resource := range []struct{ path, sha string }{
		{detPath, "4d97c44a20d30a81aad087d6a396b08f786c4635742afc391f6621f5c6ae78ae"},
		{recPath, "5825fc7ebf84ae7a412be049820b4d86d77620f204a041697b0494669b1742c5"},
		{keysPath, "d1979e9f794c464c0d2e0b70a7fe14dd978e9dc644c0e71f14158cdf8342af1b"},
	} {
		if err := verifyDocumentResource(resource.path, resource.sha); err != nil {
			return nil, err
		}
	}
	keys, err := os.ReadFile(keysPath)
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(keys) {
		return nil, fmt.Errorf("invalid UTF-8 OCR dictionary")
	}
	characters := strings.Split(strings.TrimSuffix(strings.ReplaceAll(string(keys), "\r\n", "\n"), "\n"), "\n")
	if len(characters) != 18383 {
		return nil, fmt.Errorf("incorrect OCR dictionary size")
	}
	opts, err := ort.NewSessionOptions()
	if err != nil {
		return nil, err
	}
	defer opts.Destroy()
	if err = opts.SetIntraOpNumThreads(2); err != nil {
		return nil, err
	}
	if err = opts.SetInterOpNumThreads(1); err != nil {
		return nil, err
	}
	if err = opts.SetGraphOptimizationLevel(ort.GraphOptimizationLevelEnableAll); err != nil {
		return nil, err
	}
	if err = opts.SetCpuMemArena(false); err != nil {
		return nil, err
	}
	det, err := runtime.NewSession(detPath, []string{"x"}, []string{"fetch_name_0"}, opts)
	if err != nil {
		return nil, err
	}
	rec, err := runtime.NewSession(recPath, []string{"x"}, []string{"fetch_name_0"}, opts)
	if err != nil {
		_ = det.Close()
		return nil, err
	}
	metadata, err := rec.Metadata()
	if err != nil {
		_ = rec.Close()
		_ = det.Close()
		return nil, err
	}
	embedded, ok, err := metadata.LookupCustomMetadataMap("character")
	_ = metadata.Destroy()
	if err != nil || !ok || strings.TrimSuffix(embedded, "\n") != strings.Join(characters, "\n") {
		_ = rec.Close()
		_ = det.Close()
		return nil, fmt.Errorf("recognition model dictionary metadata mismatch")
	}
	characters = append([]string{""}, characters...)
	characters = append(characters, " ")
	return &DocumentRecognizer{detector: det, recognizer: rec, characters: characters, maxPixels: maxPixels}, nil
}

func verifyDocumentResource(path, expected string) error {
	if path == "" {
		return fmt.Errorf("document model/dictionary path is required")
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 128<<20 {
		return fmt.Errorf("invalid document resource file: %s", path)
	}
	hash := sha256.New()
	if _, err = io.Copy(hash, file); err != nil {
		return err
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected {
		return fmt.Errorf("document resource SHA-256 mismatch: %s", path)
	}
	return nil
}

func (e *DocumentRecognizer) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	if err := e.recognizer.Close(); err != nil {
		return err
	}
	if err := e.detector.Close(); err != nil {
		return err
	}
	e.closed = true
	return nil
}

func (e *DocumentRecognizer) Recognize(ctx context.Context, img *image.NRGBA) ([]document.Line, error) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if img == nil {
		return nil, document.Fail(document.InvalidInput, "image is required", nil)
	}
	if e.closed {
		return nil, document.Fail(document.Unavailable, "document OCR unavailable", nil)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w <= 0 || h <= 0 || int64(w) > e.maxPixels/int64(h) {
		return nil, document.Fail(document.TooLarge, "image pixel limit exceeded", nil)
	}
	ratio := 1.0
	if min(w, h) < 736 {
		ratio = 736 / float64(min(w, h))
	}
	dw := int(math.RoundToEven(float64(int(float64(w)*ratio))/32)) * 32
	dh := int(math.RoundToEven(float64(int(float64(h)*ratio))/32)) * 32
	if dw <= 0 || dh <= 0 || int64(dw) > min(e.maxPixels, maxDocumentTensorElements/3)/int64(dh) {
		return nil, document.Fail(document.TooLarge, "resized detection image exceeds allocation limit", nil)
	}
	resized, err := document.Resize(ctx, img, dw, dh, e.maxPixels)
	if err != nil {
		return nil, err
	}
	input, err := normalizedBGR(ctx, resized, dw)
	if err != nil {
		return nil, err
	}
	shape, probabilities, err := runDocumentTensor(ctx, e.detector, []int64{1, 3, int64(dh), int64(dw)}, input)
	if err != nil {
		return nil, err
	}
	if len(shape) != 4 || shape[0] != 1 || shape[1] != 1 || shape[2] <= 0 || shape[3] <= 0 || shape[2]*shape[3] != int64(len(probabilities)) {
		return nil, fmt.Errorf("invalid detection output shape: %v", shape)
	}
	boxes, err := document.DetectionBoxes(ctx, probabilities, int(shape[3]), int(shape[2]), w, h)
	if err != nil {
		return nil, err
	}
	boxes, err = document.MergeLineBoxes(ctx, boxes)
	if err != nil {
		return nil, err
	}
	if len(boxes) == 0 {
		return []document.Line{}, nil
	}
	if len(boxes) > 1000 {
		return nil, document.Fail(document.TooLarge, "too many detected lines", nil)
	}
	crops := make([]*image.NRGBA, len(boxes))
	for i, box := range boxes {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		crops[i], err = document.CropPerspective(ctx, img, box, e.maxPixels)
		if err != nil {
			return nil, err
		}
	}
	indices := make([]int, len(crops))
	for i := range indices {
		indices[i] = i
	}
	sort.SliceStable(indices, func(i, j int) bool {
		a, b := crops[indices[i]], crops[indices[j]]
		return float64(a.Bounds().Dx())/float64(a.Bounds().Dy()) < float64(b.Bounds().Dx())/float64(b.Bounds().Dy())
	})
	lines := make([]document.Line, len(boxes))
	for start := 0; start < len(indices); start += 6 {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		batch := indices[start:min(start+6, len(indices))]
		maxRatio := 320.0 / 48
		for _, index := range batch {
			crop := crops[index]
			maxRatio = math.Max(maxRatio, float64(crop.Bounds().Dx())/float64(crop.Bounds().Dy()))
		}
		batchWidth := int(48 * maxRatio)
		timesteps := (int64(batchWidth) + 7) / 8
		if batchWidth <= 0 || int64(len(batch))*timesteps*documentClasses > maxDocumentTensorElements {
			return nil, document.Fail(document.TooLarge, "recognition output exceeds allocation limit", nil)
		}
		batchData := make([]float32, len(batch)*3*48*batchWidth)
		for position, index := range batch {
			crop := crops[index]
			width := min(int(math.Ceil(48*float64(crop.Bounds().Dx())/float64(crop.Bounds().Dy()))), batchWidth)
			resizedCrop, err := document.Resize(ctx, crop, width, 48, e.maxPixels)
			if err != nil {
				return nil, err
			}
			normalized, err := normalizedBGR(ctx, resizedCrop, batchWidth)
			if err != nil {
				return nil, err
			}
			copy(batchData[position*3*48*batchWidth:], normalized)
		}
		outShape, logits, err := runDocumentTensor(ctx, e.recognizer, []int64{int64(len(batch)), 3, 48, int64(batchWidth)}, batchData)
		if err != nil {
			return nil, err
		}
		if len(outShape) != 3 || outShape[0] != int64(len(batch)) || outShape[1] <= 0 || outShape[2] != documentClasses || outShape[0]*outShape[1]*outShape[2] != int64(len(logits)) {
			return nil, fmt.Errorf("invalid recognition output shape: %v", outShape)
		}
		lineSize := int(outShape[1]) * documentClasses
		for position, index := range batch {
			text, score, err := decodeDocumentCTC(ctx, logits[position*lineSize:(position+1)*lineSize], int(outShape[1]), e.characters)
			if err != nil {
				return nil, err
			}
			if text == "" {
				return nil, document.Fail(document.Unprocessable, "detected text could not be recognized", nil)
			}
			// Keep the enclosing rectangle for BORDER_REPLICATE cropping, but only
			// expose coordinates within the original frame to API consumers.
			box, err := boundedDocumentBox(boxes[index], w, h)
			if err != nil {
				return nil, err
			}
			lines[index] = document.Line{Text: text, Box: &box, Score: &score}
		}
	}
	return lines, nil
}

func normalizedBGR(ctx context.Context, img *image.NRGBA, paddedWidth int) ([]float32, error) {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if paddedWidth < w || paddedWidth <= 0 || h <= 0 || int64(paddedWidth) > maxDocumentTensorElements/3/int64(h) {
		return nil, document.Fail(document.TooLarge, "image tensor exceeds allocation limit", nil)
	}
	plane := paddedWidth * h
	result := make([]float32, 3*plane)
	for y := 0; y < h; y++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		for x := 0; x < w; x++ {
			pixel := y*img.Stride + x*4
			index := y*paddedWidth + x
			for channel := 0; channel < 3; channel++ {
				result[channel*plane+index] = (float32(img.Pix[pixel+2-channel])/255 - .5) / .5
			}
		}
	}
	return result, nil
}

func runDocumentTensor(ctx context.Context, session *Session, shape []int64, input []float32) ([]int64, []float32, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	n := int64(1)
	for _, dim := range shape {
		if dim <= 0 || dim > maxDocumentTensorElements/n {
			return nil, nil, document.Fail(document.TooLarge, "tensor shape exceeds allocation limit", nil)
		}
		n *= dim
	}
	if n != int64(len(input)) {
		return nil, nil, fmt.Errorf("invalid inference input length")
	}
	tensor, err := ort.NewTensor(ort.Shape(shape), input)
	if err != nil {
		return nil, nil, err
	}
	defer tensor.Destroy()
	outputs := []ort.Value{nil}
	defer func() {
		if outputs[0] != nil {
			_ = outputs[0].Destroy()
		}
	}()
	if err = session.RunContext(ctx, []ort.Value{tensor}, outputs); err != nil {
		return nil, nil, err
	}
	output, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return nil, nil, fmt.Errorf("expected float32 inference output")
	}
	if int64(len(output.GetData())) > maxDocumentTensorElements {
		return nil, nil, document.Fail(document.TooLarge, "inference output exceeds allocation limit", nil)
	}
	return append([]int64(nil), output.GetShape()...), append([]float32(nil), output.GetData()...), nil
}

func decodeDocumentCTC(ctx context.Context, values []float32, timesteps int, characters []string) (string, float64, error) {
	if timesteps <= 0 || len(characters) < 2 || int64(timesteps)*int64(len(characters)) != int64(len(values)) {
		return "", 0, fmt.Errorf("invalid CTC tensor dimensions")
	}
	var text strings.Builder
	previous := -1
	total := 0.0
	count := 0
	for step := 0; step < timesteps; step++ {
		if err := ctx.Err(); err != nil {
			return "", 0, err
		}
		row := values[step*len(characters) : (step+1)*len(characters)]
		best := 0
		for index, value := range row {
			if math.IsNaN(float64(value)) || math.IsInf(float64(value), 0) {
				return "", 0, fmt.Errorf("nonfinite CTC probability")
			}
			if value > row[best] {
				best = index
			}
		}
		if best != 0 && best != previous {
			text.WriteString(characters[best])
			probability := float64(row[best])
			if probability < 0 || probability > 1.000001 {
				return "", 0, fmt.Errorf("invalid CTC probability")
			}
			total += math.RoundToEven(math.Min(probability, 1)*100000) / 100000
			count++
		}
		previous = best
	}
	if count == 0 {
		return "", 0, nil
	}
	return text.String(), math.RoundToEven(total/float64(count)*100000) / 100000, nil
}
