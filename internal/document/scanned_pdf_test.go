package document

import (
	"context"
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func scannedPDFStub(t *testing.T, blankPages map[int]bool) *stubPDF {
	t.Helper()
	p := nativePDFStub()
	for i := range p.info.Pages {
		p.info.Pages[i].WidthPoints = 14.4
		p.info.Pages[i].HeightPoints = 10.8
	}
	p.render = func(ctx context.Context, path string, page, dpi int, out string, max int64) error {
		files, err := filepath.Glob(filepath.Join(filepath.Dir(path), "*.png"))
		if err != nil || len(files) != 0 {
			t.Errorf("previous raster not released: %v %v", files, err)
		}
		return os.WriteFile(out, imageInput(t, blankPages[page]), 0600)
	}
	return p
}

func TestScannedPDFAutoMixedSources(t *testing.T) {
	backend := scannedPDFStub(t, nil)
	backend.info.Pages[1].HasRaster = true
	backend.texts = []string{"native first page\n", "MUST NOT APPEND OR READ THIS PREFIX"}
	engine := validEngine()
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	svc := NewServiceWithPDF(engine, DefaultLimits(), backend, opts)
	defer svc.Close()
	result, err := svc.Parse(context.Background(), pdfRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.PageCount != 2 || result.Pages[0].Method != "text_layer" || result.Pages[1].Method != "ocr" || backend.extracts.Load() != 1 || engine.calls.Load() != 1 {
		t.Fatalf("wrong strategy: %+v extractions=%d OCR=%d", result, backend.extracts.Load(), engine.calls.Load())
	}
	if result.Pages[0].Text != "native first page" || strings.Contains(result.Text, "PREFIX") || strings.Count(result.Text, "Hello world") != 1 {
		t.Fatalf("mixed text duplicated/lost: %q", result.Text)
	}
	if result.Pages[1].Width != 40 || result.Pages[1].Height != 30 || result.Pages[1].Lines[0].Box == nil || result.Pages[1].Lines[0].Score == nil {
		t.Fatalf("OCR frame/score invalid: %+v", result.Pages[1])
	}
	if !strings.Contains(result.Markdown, "## Page 2\n\nHello world") {
		t.Fatalf("wrong OCR page heading %q", result.Markdown)
	}
	files, _ := os.ReadDir(opts.TempDir)
	if len(files) != 0 {
		t.Fatalf("job workspace leaked: %v", files)
	}
}

func TestScannedPDFForceAndEmptyPage(t *testing.T) {
	for _, force := range []bool{true, false} {
		backend := scannedPDFStub(t, map[int]bool{2: true})
		backend.texts = []string{"native first page\n", "\n"}
		engine := validEngine()
		opts := DefaultPDFOptions()
		if force {
			opts.Mode = "force"
		}
		svc := NewServiceWithPDF(engine, DefaultLimits(), backend, opts)
		defer svc.Close()
		result, err := svc.Parse(context.Background(), pdfRequest())
		if err != nil {
			t.Fatal(err)
		}
		if result.Pages[1].Method != "text_layer" || result.Pages[1].Text != "" || result.Pages[1].Lines == nil || len(result.Pages[1].Lines) != 0 {
			t.Fatalf("blank page dropped/misclassified: %+v", result.Pages[1])
		}
		if force {
			if backend.extracts.Load() != 0 || engine.calls.Load() != 1 || result.Pages[0].Method != "ocr" {
				t.Fatalf("force did not bypass text layer: %+v", result)
			}
		} else if engine.calls.Load() != 0 || backend.extracts.Load() != 2 {
			t.Fatal("valid text/blank unnecessarily OCRed")
		}
	}
}

func TestScannedPDFInvalidTextFallsBack(t *testing.T) {
	for _, text := range []string{"bad \ufffd text", "bad \xff text", "\v\n", "\uf123\n", "\n"} {
		backend := scannedPDFStub(t, nil)
		backend.texts[0] = text
		engine := validEngine()
		svc := NewServiceWithPDF(engine, DefaultLimits(), backend, DefaultPDFOptions())
		result, err := svc.Parse(context.Background(), pdfRequest())
		_ = svc.Close()
		if err != nil || engine.calls.Load() != 1 || result.Pages[0].Method != "ocr" || strings.Contains(result.Text, "bad") {
			t.Fatalf("bad text was not replaced by OCR: source=%q result=%+v err=%v", text, result, err)
		}
	}
}

func TestScannedPDFFailureIsAtomic(t *testing.T) {
	for _, failure := range []error{Fail(Unprocessable, "second page failed", nil), context.Canceled, context.DeadlineExceeded} {
		backend := scannedPDFStub(t, nil)
		backend.info.Pages[1].HasRaster = true
		baseRender := backend.render
		backend.render = func(ctx context.Context, path string, page, dpi int, out string, max int64) error {
			if page == 2 {
				return failure
			}
			return baseRender(ctx, path, page, dpi, out, max)
		}
		opts := DefaultPDFOptions()
		opts.TempDir = t.TempDir()
		svc := NewServiceWithPDF(validEngine(), DefaultLimits(), backend, opts)
		result, err := svc.Parse(context.Background(), pdfRequest())
		_ = svc.Close()
		if err == nil || result.PageCount != 0 || len(result.Pages) != 0 {
			t.Fatalf("partial successful document returned: %+v %v", result, err)
		}
		if !errors.Is(err, failure) {
			t.Fatalf("wrong failure %v vs %v", err, failure)
		}
		files, _ := os.ReadDir(opts.TempDir)
		if len(files) != 0 {
			t.Fatalf("failed job leaked files: %v", files)
		}
	}
}

func TestScannedPDFReturnBoxesDoesNotChangeLayout(t *testing.T) {
	backend := scannedPDFStub(t, nil)
	backend.info.Pages[0].HasRaster = true
	score := .9
	a := Box{{1, 1}, {10, 1}, {10, 3}, {1, 3}}
	b := Box{{1, 15}, {10, 15}, {10, 17}, {1, 17}}
	engine := &testEngine{run: func(context.Context, *image.NRGBA) ([]Line, error) {
		return []Line{{Text: "first", Box: &a, Score: &score}, {Text: "second", Box: &b, Score: &score}}, nil
	}}
	svc := NewServiceWithPDF(engine, DefaultLimits(), backend, DefaultPDFOptions())
	defer svc.Close()
	with, err := svc.Parse(context.Background(), pdfRequest())
	if err != nil {
		t.Fatal(err)
	}
	req := pdfRequest()
	req.ReturnBoxes = false
	without, err := svc.Parse(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if with.Text != without.Text || with.Markdown != without.Markdown || !strings.Contains(with.Markdown, "first\n\nsecond") || without.Pages[0].Lines[0].Box != nil {
		t.Fatalf("optional boxes changed layout: with=%q without=%q", with.Markdown, without.Markdown)
	}
}

type failedTextPDF struct {
	*stubPDF
	textError error
}

func (p *failedTextPDF) ExtractText(ctx context.Context, path string, page int) (string, error) {
	if page == 1 {
		return "", p.textError
	}
	return p.stubPDF.ExtractText(ctx, path, page)
}

func TestScannedPDFEncodingFallbackDoesNotHideCorruption(t *testing.T) {
	for _, encoding := range []bool{true, false} {
		base := scannedPDFStub(t, nil)
		failure := Fail(Unprocessable, "fatal PDF syntax", nil)
		if encoding {
			failure = Fail(Unprocessable, "unextractable text encoding", errPDFTextEncoding)
		}
		backend := &failedTextPDF{stubPDF: base, textError: failure}
		engine := validEngine()
		svc := NewServiceWithPDF(engine, DefaultLimits(), backend, DefaultPDFOptions())
		result, err := svc.Parse(context.Background(), pdfRequest())
		_ = svc.Close()
		if encoding {
			if err != nil || result.Pages[0].Method != "ocr" || engine.calls.Load() != 1 {
				t.Fatalf("encoding did not fall back: %+v %v", result, err)
			}
		} else if KindOf(err) != Unprocessable || result.PageCount != 0 || engine.calls.Load() != 0 {
			t.Fatalf("corruption was hidden by OCR: %+v %v", result, err)
		}
	}
}

func TestScannedPDFCancellationRetainsSlotAndStopsLaterPages(t *testing.T) {
	for _, stage := range []string{"render", "inference"} {
		t.Run(stage, func(t *testing.T) {
			backend := scannedPDFStub(t, nil)
			for i := range backend.info.Pages {
				backend.info.Pages[i].HasRaster = true
			}
			entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var renders atomic.Int32
			render := backend.render
			backend.render = func(ctx context.Context, path string, page, dpi int, out string, max int64) error {
				renders.Add(1)
				if stage == "render" {
					close(entered)
					<-ctx.Done()
					close(canceled)
					<-release
					return ctx.Err()
				}
				return render(ctx, path, page, dpi, out, max)
			}
			engine := validEngine()
			if stage == "inference" {
				engine.run = func(ctx context.Context, _ *image.NRGBA) ([]Line, error) {
					close(entered)
					<-ctx.Done()
					close(canceled)
					<-release
					return nil, ctx.Err()
				}
			}
			limits := DefaultLimits()
			limits.Timeout = 20 * time.Millisecond
			opts := DefaultPDFOptions()
			opts.TempDir = t.TempDir()
			svc := NewServiceWithPDF(engine, limits, backend, opts)
			defer func() {
				select {
				case <-release:
				default:
					close(release)
				}
				_ = svc.Close()
			}()
			done := make(chan error, 1)
			go func() { _, err := svc.Parse(context.Background(), pdfRequest()); done <- err }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("work did not start")
			}
			select {
			case <-canceled:
			case <-time.After(time.Second):
				t.Fatal("deadline did not reach work")
			}
			if next, err := svc.Acquire(context.Background()); err == nil {
				next.Close()
				t.Fatal("slot released while native work was blocked")
			} else if KindOf(err) != Busy {
				t.Fatal(err)
			}
			if stage == "inference" {
				files, _ := filepath.Glob(filepath.Join(opts.TempDir, "*", "*.png"))
				if len(files) != 0 {
					t.Fatalf("raster not removed before OCR %v", files)
				}
			}
			close(release)
			select {
			case err := <-done:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("work did not finish")
			}
			if renders.Load() != 1 || backend.extracts.Load() != 0 {
				t.Fatalf("remaining pages processed: renders=%d extracts=%d", renders.Load(), backend.extracts.Load())
			}
			files, _ := os.ReadDir(opts.TempDir)
			if len(files) != 0 {
				t.Fatalf("canceled job leaked files %v", files)
			}
		})
	}
}

func TestScannedPDFRenderTemporaryCap(t *testing.T) {
	backend := scannedPDFStub(t, nil)
	backend.info.Pages[0].HasRaster = true
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	opts.MaxTempBytes = int64(len(pdfRequest().Data)) + 1
	svc := NewServiceWithPDF(validEngine(), DefaultLimits(), backend, opts)
	defer svc.Close()
	result, err := svc.Parse(context.Background(), pdfRequest())
	if KindOf(err) != TooLarge || result.PageCount != 0 {
		t.Fatalf("temporary render limit ignored: %+v %v", result, err)
	}
	files, _ := os.ReadDir(opts.TempDir)
	if len(files) != 0 {
		t.Fatalf("failed job leaked files %v", files)
	}
}

func TestScannedPDFWhitespaceIsNotRecognizedText(t *testing.T) {
	backend := scannedPDFStub(t, nil)
	backend.info.Pages[0].HasRaster = true
	score := .9
	box := Box{{1, 1}, {10, 1}, {10, 3}, {1, 3}}
	engine := &testEngine{run: func(context.Context, *image.NRGBA) ([]Line, error) {
		return []Line{{Text: " \t ", Score: &score, Box: &box}}, nil
	}}
	svc := NewServiceWithPDF(engine, DefaultLimits(), backend, DefaultPDFOptions())
	defer svc.Close()
	result, err := svc.Parse(context.Background(), pdfRequest())
	if KindOf(err) != Unprocessable || result.PageCount != 0 {
		t.Fatalf("nonblank page accepted without effective text: %+v %v", result, err)
	}
}

type encodingOutputPDF struct {
	*stubPDF
	extractor PDFBackend
}

func (p *encodingOutputPDF) ExtractText(ctx context.Context, path string, page int) (string, error) {
	return p.extractor.ExtractText(ctx, path, page)
}

func TestScannedPDFEncodingFailureStillCountsExtractedBytes(t *testing.T) {
	extractor, _, _ := helperBackend(t, "largeinvalidutf8")
	extractor.outputLimit = 32 << 20
	backend := &encodingOutputPDF{stubPDF: scannedPDFStub(t, nil), extractor: extractor}
	engine := validEngine()
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	svc := NewServiceWithPDF(engine, DefaultLimits(), backend, opts)
	defer svc.Close()
	result, err := svc.Parse(context.Background(), pdfRequest())
	if KindOf(err) != TooLarge || result.PageCount != 0 || engine.calls.Load() != 1 {
		t.Fatalf("two 20MiB invalid layers bypassed 32MiB extraction budget: pages=%d OCR=%d err=%v", result.PageCount, engine.calls.Load(), err)
	}
	files, _ := os.ReadDir(opts.TempDir)
	if len(files) != 0 {
		t.Fatalf("failed job leaked files %v", files)
	}
}

func TestScannedPDFEncodingFailureStillCountsExtractedLines(t *testing.T) {
	extractor, _, _ := helperBackend(t, "invalidmanylines")
	backend := &encodingOutputPDF{stubPDF: scannedPDFStub(t, nil), extractor: extractor}
	engine := validEngine()
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	svc := NewServiceWithPDF(engine, DefaultLimits(), backend, opts)
	defer svc.Close()
	result, err := svc.Parse(context.Background(), pdfRequest())
	if KindOf(err) != TooLarge || result.PageCount != 0 || engine.calls.Load() != 0 {
		t.Fatalf("discarded layer bypassed 100000-line extraction limit: pages=%d OCR=%d err=%v", result.PageCount, engine.calls.Load(), err)
	}
	files, _ := os.ReadDir(opts.TempDir)
	if len(files) != 0 {
		t.Fatalf("failed job leaked files %v", files)
	}
}

func TestScannedPDFDiscardedLayersHaveCumulativeLineLimit(t *testing.T) {
	for _, firstInvalid := range []bool{false, true} {
		backend := scannedPDFStub(t, nil)
		valid := strings.Repeat("x\n", 60000)
		invalid := strings.Repeat("x\n", 59999) + "\ufffd\n"
		backend.texts = []string{valid, invalid}
		expectedOCR := int32(0)
		if firstInvalid {
			backend.texts[0] = invalid
			expectedOCR = 1
		}
		engine := validEngine()
		svc := NewServiceWithPDF(engine, DefaultLimits(), backend, DefaultPDFOptions())
		result, err := svc.Parse(context.Background(), pdfRequest())
		_ = svc.Close()
		if KindOf(err) != TooLarge || result.PageCount != 0 || engine.calls.Load() != expectedOCR {
			t.Fatalf("discarded raw line count was not cumulative: firstInvalid=%t pages=%d OCR=%d err=%v", firstInvalid, result.PageCount, engine.calls.Load(), err)
		}
	}
}
