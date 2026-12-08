//go:build document_integration

package onnx

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"image"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	ort "github.com/yalue/onnxruntime_go"
	"ocr_api/internal/document"
)

type pdfCorpusPage struct {
	Text   string   `json:"text"`
	Lines  []string `json:"lines"`
	Method string   `json:"method"`
	Blank  bool     `json:"blank"`
}

type pdfCorpusCase struct {
	ID, Path, Kind, SHA256 string
	ExpectError            string          `json:"expect_error"`
	Pages                  []pdfCorpusPage `json:"pages"`
}

type pdfCorpusMetrics struct {
	Pages          int     `json:"pages"`
	ReferenceChars int     `json:"reference_chars"`
	Edits          int     `json:"edits"`
	CER            float64 `json:"cer"`
	MaxPageCER     float64 `json:"max_page_cer"`
	OrderPassed    bool    `json:"order_passed"`
}

type pdfCorpusInference struct {
	width, height int
	lines         []document.Line
}

// The suite is serial. Record, without replacing, each real model inference.
type pdfCorpusEngine struct {
	document.Engine
	calls []pdfCorpusInference
}

func (e *pdfCorpusEngine) Recognize(ctx context.Context, img *image.NRGBA) ([]document.Line, error) {
	lines, err := e.Engine.Recognize(ctx, img)
	if err != nil {
		return lines, err
	}
	snapshot := make([]document.Line, len(lines))
	for i, line := range lines {
		snapshot[i] = line
		if line.Box != nil {
			box := *line.Box
			snapshot[i].Box = &box
		}
		if line.Score != nil {
			score := *line.Score
			snapshot[i].Score = &score
		}
	}
	e.calls = append(e.calls, pdfCorpusInference{img.Bounds().Dx(), img.Bounds().Dy(), snapshot})
	return lines, nil
}

// This is an opt-in real-model qualification, not a mock or an HTTP test.
func TestDocumentPDFCorpus(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, "testdata/document/manifest.json")
	manifestBytes := pdfCorpusRead(t, manifestPath)
	const manifestSHA = "922c869b8b8db17e7c195649facd0a51e57421e760b482dc1f28695f4a4018d7"
	if got := fmt.Sprintf("%x", sha256.Sum256(manifestBytes)); got != manifestSHA {
		t.Fatalf("fixed manifest changed: %s", got)
	}
	var manifest struct{ Cases []pdfCorpusCase }
	if err = json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	cases := make([]pdfCorpusCase, 0, 7)
	for _, c := range manifest.Cases {
		if c.Kind == "pdf" {
			cases = append(cases, c)
		}
	}
	if len(cases) != 7 {
		t.Fatalf("want seven fixed PDF cases, got %d", len(cases))
	}
	toolDir := filepath.Join(root, "tools/poppler")
	backend, err := document.NewPopplerBackend(toolDir)
	if err != nil {
		t.Fatalf("real hash-pinned Poppler required: %v", err)
	}
	rt, err := NewRuntime(filepath.Join(root, "onnxruntime.dll"))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	runtimeVersion := ort.GetVersion()
	legacy, err := NewRecognizerWithRuntime(rt, filepath.Join(root, "common_old.onnx"), filepath.Join(root, "common_old.charset.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	engine, err := NewDocumentRecognizer(rt, filepath.Join(root, "models/document/ch_PP-OCRv5_mobile_det.onnx"), filepath.Join(root, "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx"), filepath.Join(root, "models/document/ppocrv5_dict.txt"), 25000000)
	if err != nil {
		t.Fatal(err)
	}
	options := document.DefaultPDFOptions()
	options.TempDir = t.TempDir()
	audited := &pdfCorpusEngine{Engine: engine}
	service := document.NewServiceWithPDF(audited, document.DefaultLimits(), backend, options)
	defer service.Close()
	auto, forced := pdfCorpusMetrics{OrderPassed: true}, pdfCorpusMetrics{OrderPassed: true}
	records := make([]map[string]any, 0, 12)
	for _, c := range cases {
		inputPath := filepath.Join(root, "testdata/document", filepath.FromSlash(c.Path))
		input := pdfCorpusRead(t, inputPath)
		if got := fmt.Sprintf("%x", sha256.Sum256(input)); got != c.SHA256 {
			t.Fatalf("fixture %s SHA changed: got %s want %s", c.ID, got, c.SHA256)
		}
		modes := []string{"auto"}
		if c.ExpectError == "" {
			modes = append(modes, "force")
		}
		for _, mode := range modes {
			t.Run(c.ID+"/"+mode, func(t *testing.T) {
				started := time.Now()
				audited.calls = nil
				result, parseErr := service.Parse(context.Background(), document.Request{Data: input, ReturnBoxes: true, OCRMode: mode})
				status := pdfCorpusStatus(parseErr)
				wantStatus := 200
				if c.ExpectError != "" {
					wantStatus = 422
				}
				record := map[string]any{"id": c.ID, "mode": mode, "fixture_sha256": c.SHA256, "expected_pages": c.Pages, "expected_error": c.ExpectError, "expected_status": wantStatus, "service_status": status, "result": result}
				defer func() {
					record["passed"] = !t.Failed()
					record["elapsed_ms"] = time.Since(started).Milliseconds()
					records = append(records, record)
				}()
				if parseErr != nil {
					record["error"] = parseErr.Error()
					record["error_kind"] = document.KindOf(parseErr)
				}
				if status != wantStatus {
					t.Errorf("service status=%d want=%d error=%v", status, wantStatus, parseErr)
				}
				if c.ExpectError != "" {
					if !reflect.DeepEqual(result, document.Result{}) {
						t.Error("failed PDF returned partial results")
					}
					return
				}
				if parseErr != nil {
					return
				}
				if result.PageCount != len(c.Pages) || len(result.Pages) != len(c.Pages) {
					t.Errorf("incomplete PDF: page_count=%d pages=%d expected=%d", result.PageCount, len(result.Pages), len(c.Pages))
					return
				}
				metrics := &auto
				if mode == "force" {
					metrics = &forced
				}
				pageRecords := make([]map[string]any, 0, len(c.Pages))
				texts := make([]string, len(c.Pages))
				inferenceIndex, allInferenceMatches := 0, true
				for i, expected := range c.Pages {
					page := result.Pages[i]
					texts[i] = page.Text
					method := expected.Method
					if mode == "force" && !expected.Blank {
						method = "ocr"
					}
					if page.Page != i+1 || page.Method != method {
						t.Errorf("page %d number/method got %d/%s want %s", i+1, page.Page, page.Method, method)
					}
					if expected.Blank && (page.Text != "" || len(page.Lines) != 0 || page.Method != "text_layer") {
						t.Errorf("blank page %d not preserved: %+v", i+1, page)
					}
					// Compare dimensions with an independent real Poppler render at the configured DPI.
					renderDir := t.TempDir()
					renderInput := filepath.Join(renderDir, "input.pdf")
					if err := os.WriteFile(renderInput, input, 0600); err != nil {
						t.Fatal(err)
					}
					renderPath := filepath.Join(renderDir, fmt.Sprintf("blank-%d.png", i+1))
					if err := backend.RenderPage(context.Background(), renderInput, i+1, options.DPI, renderPath, 128<<20); err != nil {
						t.Fatalf("independent render: %v", err)
					}
					f, err := os.Open(renderPath)
					if err != nil {
						t.Fatal(err)
					}
					frame, _, decodeErr := image.DecodeConfig(f)
					closeErr := f.Close()
					if decodeErr != nil || closeErr != nil {
						t.Fatalf("render dimensions: decode=%v close=%v", decodeErr, closeErr)
					}
					if page.Width != frame.Width || page.Height != frame.Height {
						t.Errorf("page %d frame=%dx%d actual render=%dx%d DPI=%d", i+1, page.Width, page.Height, frame.Width, frame.Height, options.DPI)
					}
					pdfCorpusLines(t, page)
					inferenceMatches := true
					if method == "ocr" {
						inferenceMatches = inferenceIndex < len(audited.calls)
						if inferenceMatches {
							call := audited.calls[inferenceIndex]
							inferenceMatches = call.width == frame.Width && call.height == frame.Height && len(call.lines) == len(page.Lines)
							if inferenceMatches {
								for n, line := range page.Lines {
									raw := call.lines[n]
									inferenceMatches = inferenceMatches && line.Text == raw.Text && reflect.DeepEqual(line.Score, raw.Score) && reflect.DeepEqual(line.Box, raw.Box)
								}
							}
						}
						inferenceIndex++
						if !inferenceMatches {
							t.Errorf("page %d output differs from real engine render-pixel coordinates/scores/text", i+1)
						}
					}
					allInferenceMatches = allInferenceMatches && inferenceMatches
					reference := scoreText(expected.Text)
					edits := runeDistance(reference, scoreText(page.Text))
					cer := float64(edits) / float64(max(1, len(reference)))
					order := pdfCorpusOrder(expected.Lines, page.Lines)
					metrics.Pages++
					metrics.ReferenceChars += len(reference)
					metrics.Edits += edits
					metrics.MaxPageCER = max(metrics.MaxPageCER, cer)
					metrics.OrderPassed = metrics.OrderPassed && order
					pageRecords = append(pageRecords, map[string]any{"page": i + 1, "expected_method": method, "actual_method": page.Method, "reference_chars": len(reference), "edits": edits, "cer": cer, "order_passed": order, "render_width": frame.Width, "render_height": frame.Height, "real_engine_result_identity": inferenceMatches})
					if cer > .10 || !order {
						t.Errorf("page %d CER=%.6f order=%v\nexpected: %s\nactual: %s", i+1, cer, order, expected.Text, page.Text)
					}
					if method == "text_layer" && page.Text != expected.Text {
						t.Errorf("native page %d changed exact text", i+1)
					}
				}
				record["pages"] = pageRecords
				if inferenceIndex != len(audited.calls) {
					allInferenceMatches = false
					t.Errorf("expected %d whole-page OCR calls, got %d", inferenceIndex, len(audited.calls))
				}
				record["real_engine_result_identity"] = allInferenceMatches
				if result.Text != strings.Join(texts, "\n\n") {
					t.Error("document text does not preserve all pages in order")
				}
				for i := range c.Pages {
					if strings.Count(result.Markdown, fmt.Sprintf("## Page %d", i+1)) != 1 {
						t.Errorf("markdown page %d missing or duplicated", i+1)
					}
				}
				if c.ID == "same_page_mixed" {
					for _, expected := range c.Pages[0].Lines {
						count := 0
						for _, line := range result.Pages[0].Lines {
							if float64(runeDistance(scoreText(expected), scoreText(line.Text)))/float64(max(1, len(scoreText(expected)))) <= .10 {
								count++
							}
						}
						if count != 1 {
							t.Errorf("mixed native/image line must appear once: %q count=%d", expected, count)
						}
					}
					for _, line := range result.Pages[0].Lines {
						if strings.Count(result.Markdown, line.Text) != 1 {
							t.Errorf("mixed markdown repeats/omits recognized line %q", line.Text)
						}
					}
				}
				without, err := service.Parse(context.Background(), document.Request{Data: input, ReturnBoxes: false, OCRMode: mode})
				if err != nil {
					t.Fatalf("return_boxes=false: %v", err)
				}
				parity := pdfCorpusWithoutBoxes(t, result, without)
				record["return_boxes_false_only_omits_coordinates"] = parity
				if !parity {
					t.Error("return_boxes=false changed data other than coordinates/elapsed_ms")
				}
			})
		}
	}
	for name, metrics := range map[string]*pdfCorpusMetrics{"auto": &auto, "force": &forced} {
		metrics.CER = float64(metrics.Edits) / float64(max(metrics.ReferenceChars, 1))
		if metrics.Pages != 9 || metrics.CER > .05 || metrics.MaxPageCER > .10 || !metrics.OrderPassed {
			t.Errorf("%s metrics: %+v (want 9 pages, overall CER<=.05, each<=.10, strict order)", name, *metrics)
		}
	}
	if err := service.Close(); err != nil {
		t.Errorf("close document engine: %v", err)
	}
	old, _, oldErr := legacy.Recognize(context.Background(), pdfCorpusRead(t, filepath.Join(root, "captcha1.png")), false, "", false)
	if oldErr != nil || old != "MtJe" {
		t.Errorf("document close broke old recognizer: %q %v", old, oldErr)
	}
	leftovers, err := os.ReadDir(options.TempDir)
	workspacesRemoved := err == nil && len(leftovers) == 0
	if err != nil || len(leftovers) != 0 {
		t.Errorf("PDF workspaces leaked: count=%d err=%v", len(leftovers), err)
	}
	if reportPath := os.Getenv("OCR_PDF_VALIDATION_REPORT"); reportPath != "" {
		wantPath := filepath.Join(root, "docs/deeptutor-ocr-scanned-pdf-validation.json")
		actualPath, err := filepath.Abs(reportPath)
		if err != nil || !strings.EqualFold(filepath.Clean(actualPath), filepath.Clean(wantPath)) {
			t.Fatalf("report destination must be %s", wantPath)
		}
		resources := make([]map[string]string, 0, 10)
		for _, relative := range []string{"onnxruntime.dll", "common_old.onnx", "common_old.charset.json", "models/document/ch_PP-OCRv5_mobile_det.onnx", "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx", "models/document/ppocrv5_dict.txt", "tools/poppler/Library/bin/pdfinfo.exe", "tools/poppler/Library/bin/pdftotext.exe", "tools/poppler/Library/bin/pdftoppm.exe", "tools/poppler/Library/bin/pdfimages.exe"} {
			path := filepath.Join(root, filepath.FromSlash(relative))
			resources = append(resources, map[string]string{"path": path, "sha256": fmt.Sprintf("%x", sha256.Sum256(pdfCorpusRead(t, path)))})
		}
		report := map[string]any{"scope": "OCR005 real Go model and pinned Poppler on seven fixed synthetic PDFs; service status mapping, not HTTP/NAS/endurance qualification", "source_base": "37beb0c", "source_state": "workingtree", "created_utc": time.Now().UTC().Format(time.RFC3339), "go_version": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH, "runtime_version": runtimeVersion, "resources": resources, "manifest_sha256": manifestSHA, "render_dpi": options.DPI, "normalization": "existing scoreText: NFC and CRLF/CR to LF then remove LF only; English spaces, punctuation and case retained", "thresholds": map[string]float64{"overall_cer": .05, "each_page_cer": .10}, "auto_metrics": auto, "forced_metrics_separate_denominator": forced, "case_runs": records, "legacy_after_document_close": old, "legacy_after_document_close_passed": oldErr == nil && old == "MtJe", "temporary_workspaces_removed": workspacesRemoved, "passed": !t.Failed()}
		payload, err := json.MarshalIndent(report, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(wantPath, append(payload, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("real PDF corpus: auto=%+v forced=%+v legacy=%q cases=%d", auto, forced, old, len(records))
}

func pdfCorpusRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func pdfCorpusStatus(err error) int {
	if err == nil {
		return 200
	}
	switch document.KindOf(err) {
	case document.Unprocessable:
		return 422
	case document.TooLarge:
		return 413
	case document.Unavailable:
		return 503
	case document.Timeout:
		return 504
	case document.Canceled:
		return 408
	case document.Unsupported:
		return 415
	case document.Busy:
		return 429
	case document.InvalidInput:
		return 400
	default:
		return 500
	}
}

func pdfCorpusOrder(expected []string, actual []document.Line) bool {
	if len(expected) != len(actual) {
		return false
	}
	for i, wanted := range expected {
		nearest, best := -1, int(^uint(0)>>1)
		for j, line := range actual {
			if d := runeDistance(scoreText(wanted), scoreText(line.Text)); d < best {
				nearest, best = j, d
			}
		}
		if nearest != i {
			return false
		}
	}
	return true
}

func pdfCorpusLines(t *testing.T, page document.Page) {
	t.Helper()
	for i, line := range page.Lines {
		if page.Method == "text_layer" {
			if line.Score != nil || line.Box != nil {
				t.Errorf("native page %d line %d has invented score/box", page.Page, i)
			}
			continue
		}
		if line.Score == nil || math.IsNaN(*line.Score) || math.IsInf(*line.Score, 0) || *line.Score <= 0 || *line.Score > 1 {
			t.Errorf("OCR page %d line %d lacks real valid confidence", page.Page, i)
		}
		if line.Box == nil {
			t.Errorf("OCR page %d line %d lacks box", page.Page, i)
			continue
		}
		b := *line.Box
		for _, p := range b {
			if math.IsNaN(p[0]) || math.IsNaN(p[1]) || math.IsInf(p[0], 0) || math.IsInf(p[1], 0) || p[0] < 0 || p[1] < 0 || p[0] > float64(page.Width) || p[1] > float64(page.Height) {
				t.Errorf("OCR page %d line %d box outside render frame: %v", page.Page, i, b)
			}
		}
		if b[0][0]+b[3][0] >= b[1][0]+b[2][0] || b[0][1]+b[1][1] >= b[2][1]+b[3][1] {
			t.Errorf("page %d line %d box not TL,TR,BR,BL: %v", page.Page, i, b)
		}
		for j := range b {
			a, c, d := b[j], b[(j+1)%4], b[(j+2)%4]
			if (c[0]-a[0])*(d[1]-c[1])-(c[1]-a[1])*(d[0]-c[0]) <= 0 {
				t.Errorf("page %d line %d box not nondegenerate clockwise: %v", page.Page, i, b)
			}
		}
	}
}

func pdfCorpusWithoutBoxes(t *testing.T, with, without document.Result) bool {
	t.Helper()
	toMap := func(result document.Result) map[string]any {
		data, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		var value map[string]any
		if err := json.Unmarshal(data, &value); err != nil {
			t.Fatal(err)
		}
		delete(value, "elapsed_ms")
		return value
	}
	want, got := toMap(with), toMap(without)
	for _, p := range want["pages"].([]any) {
		for _, l := range p.(map[string]any)["lines"].([]any) {
			line := l.(map[string]any)
			if _, exists := line["box"]; !exists {
				t.Error("return_boxes=true line omitted box key")
			}
			delete(line, "box")
		}
	}
	for _, p := range got["pages"].([]any) {
		for _, l := range p.(map[string]any)["lines"].([]any) {
			if _, exists := l.(map[string]any)["box"]; exists {
				t.Error("return_boxes=false retained box key")
				return false
			}
		}
	}
	return reflect.DeepEqual(want, got)
}
