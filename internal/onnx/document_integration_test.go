//go:build document_integration

package onnx

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	ort "github.com/yalue/onnxruntime_go"
	"golang.org/x/text/unicode/norm"
	"ocr_api/internal/document"
)

func TestDocumentImageCorpus(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(filepath.Join(root, "onnxruntime.dll"))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	legacy, err := NewRecognizerWithRuntime(rt, filepath.Join(root, "common_old.onnx"), filepath.Join(root, "common_old.charset.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	e, err := NewDocumentRecognizer(rt, filepath.Join(root, "models/document/ch_PP-OCRv5_mobile_det.onnx"), filepath.Join(root, "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx"), filepath.Join(root, "models/document/ppocrv5_dict.txt"), 25000000)
	if err != nil {
		t.Fatal(err)
	}
	s := document.NewService(e, document.DefaultLimits())
	defer s.Close()
	if err = rt.Close(); err == nil {
		t.Fatal("runtime closed with live old/new sessions")
	}
	var manifest struct {
		Cases []struct {
			ID, Path, Kind string
			Pages          []struct {
				Text  string
				Lines []string
			}
		}
	}
	data, err := os.ReadFile(filepath.Join(root, "testdata/document/manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	var records []map[string]any
	total, edits := 0, 0
	maxCER := 0.0
	allOrder := true
	for _, c := range manifest.Cases {
		if c.Kind != "image" {
			continue
		}
		t.Run(c.ID, func(t *testing.T) {
			input, err := os.ReadFile(filepath.Join(root, "testdata/document", c.Path))
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			result, err := s.Parse(context.Background(), document.Request{Data: input, ReturnBoxes: true})
			if err != nil {
				t.Fatal(err)
			}
			reference, actual := scoreText(c.Pages[0].Text), scoreText(result.Text)
			distance := runeDistance(reference, actual)
			cer := float64(distance) / float64(len(reference))
			order := len(result.Pages[0].Lines) == len(c.Pages[0].Lines)
			if order {
				for i, wanted := range c.Pages[0].Lines {
					nearest, best := 0, int(^uint(0)>>1)
					for j, line := range result.Pages[0].Lines {
						d := runeDistance(scoreText(wanted), scoreText(line.Text))
						if d < best {
							nearest, best = j, d
						}
					}
					if nearest != i {
						order = false
					}
				}
			}
			total += len(reference)
			edits += distance
			maxCER = max(maxCER, cer)
			allOrder = allOrder && order
			records = append(records, map[string]any{"id": c.ID, "reference": c.Pages[0].Text, "result": result, "cer": cer, "edits": distance, "reference_chars": len(reference), "order_passed": order, "elapsed_ms": time.Since(start).Milliseconds()})
			if cer > .10 || !order {
				t.Errorf("CER %.4f order %v\nexpected: %s\nactual: %s", cer, order, c.Pages[0].Text, result.Text)
			}
		})
	}
	cer := float64(edits) / float64(max(total, 1))
	if cer > .05 || len(records) != 11 {
		t.Errorf("corpus CER %.4f images %d", cer, len(records))
	}
	// Cancel an actual model Run, then verify cancellation does not poison reuse.
	input, err := ort.NewTensor(ort.NewShape(1, 3, 736, 736), make([]float32, 3*736*736))
	if err != nil {
		t.Fatal(err)
	}
	outputs := []ort.Value{nil}
	limited, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	started := time.Now()
	cancelErr := e.detector.RunContext(limited, []ort.Value{input}, outputs)
	cancel()
	if outputs[0] != nil {
		_ = outputs[0].Destroy()
	}
	_ = input.Destroy()
	if !errors.Is(cancelErr, context.DeadlineExceeded) || time.Since(started) > 2*time.Second {
		t.Fatalf("native cancellation: %v elapsed=%v", cancelErr, time.Since(started))
	}
	probe, err := os.ReadFile(filepath.Join(root, "testdata/document/images/mixed.png"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Parse(context.Background(), document.Request{Data: probe}); err != nil {
		t.Fatalf("cancellation poisoned next native run: %v", err)
	}
	shared, err := document.DecodeImage(context.Background(), probe, 25000000)
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	parallelErrors := make(chan error, 2)
	for range 2 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			lines, err := e.Recognize(context.Background(), shared)
			if err == nil && (len(lines) != 3 || !strings.Contains(lines[1].Text, "We planted three seeds")) {
				err = fmt.Errorf("concurrent inference returned wrong result")
			}
			parallelErrors <- err
		}()
	}
	workers.Wait()
	close(parallelErrors)
	for parallelErr := range parallelErrors {
		if parallelErr != nil {
			t.Fatal(parallelErr)
		}
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	captcha, err := os.ReadFile(filepath.Join(root, "captcha1.png"))
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := legacy.Recognize(context.Background(), captcha, false, "", false)
	if err != nil || old != "MtJe" {
		t.Fatalf("new engine close broke old recognizer: %q %v", old, err)
	}
	if reportPath := os.Getenv("OCR_VALIDATION_REPORT"); reportPath != "" {
		dllBytes, err := os.ReadFile(filepath.Join(root, "onnxruntime.dll"))
		if err != nil {
			t.Fatal(err)
		}
		dllHash := sha256.Sum256(dllBytes)
		report := map[string]any{"scope": "OCR-002 native Go image pipeline on fixed synthetic corpus; no PDF/NAS claim", "created_utc": time.Now().UTC().Format(time.RFC3339), "go_version": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH, "runtime_version": ort.GetVersion(), "dll_sha256": fmt.Sprintf("%x", dllHash), "passed": !t.Failed(), "image_cases": len(records), "reference_chars": total, "edits": edits, "cer": cer, "max_page_cer": maxCER, "order_passed": allOrder, "native_cancellation_passed": errors.Is(cancelErr, context.DeadlineExceeded), "parallel_session_reuse_passed": true, "legacy_after_document_close": old, "cases": records}
		payload, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(reportPath, append(payload, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("native Go corpus: images=%d chars=%d edits=%d CER=%.6f max=%.6f order=%v", len(records), total, edits, cer, maxCER, allOrder)
}
func scoreText(text string) []rune {
	return []rune(strings.ReplaceAll(norm.NFC.String(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")), "\n", ""))
}
func runeDistance(a, b []rune) int {
	previous := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i, c := range a {
		current := make([]int, len(b)+1)
		current[0] = i + 1
		for j, d := range b {
			cost := 0
			if c != d {
				cost = 1
			}
			current[j+1] = min(current[j]+1, previous[j+1]+1, previous[j]+cost)
		}
		previous = current
	}
	return previous[len(b)]
}
