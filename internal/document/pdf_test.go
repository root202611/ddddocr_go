package document

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type stubPDF struct {
	info     PDFInfo
	texts    []string
	err      error
	inspect  func(context.Context, string, int) (PDFInfo, error)
	render   func(context.Context, string, int, int, string, int64) error
	extracts atomic.Int32
}

func (p *stubPDF) Inspect(ctx context.Context, path string, max int) (PDFInfo, error) {
	if p.inspect != nil {
		return p.inspect(ctx, path, max)
	}
	return p.info, p.err
}
func (p *stubPDF) ExtractText(ctx context.Context, path string, page int) (string, error) {
	p.extracts.Add(1)
	return p.texts[page-1], p.err
}
func (p *stubPDF) RenderPage(ctx context.Context, path string, page, dpi int, out string, max int64) error {
	if p.render != nil {
		return p.render(ctx, path, page, dpi, out, max)
	}
	return errors.New("unexpected render")
}
func nativePDFStub() *stubPDF {
	return &stubPDF{info: PDFInfo{Pages: []PDFPageInfo{{Page: 1, WidthPoints: 640, HeightPoints: 180}, {Page: 2, WidthPoints: 640, HeightPoints: 180}}}, texts: []string{"  Native English spaces\n\n中文第二行\n", "# next page\n"}}
}
func pdfRequest() Request {
	return Request{Data: []byte("%PDF-1.7\nexample"), FileName: "../../hostile.pdf", ReturnBoxes: true}
}

func TestNativePDFServiceResultAndCoordinates(t *testing.T) {
	backend := nativePDFStub()
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	engine := validEngine()
	svc := NewServiceWithPDF(engine, DefaultLimits(), backend, opts)
	defer svc.Close()
	result, err := svc.Parse(context.Background(), pdfRequest())
	if err != nil {
		t.Fatal(err)
	}
	if result.PageCount != 2 || len(result.Pages) != 2 || result.Pages[0].Method != "text_layer" || result.Pages[0].Width != 1778 || result.Pages[0].Height != 500 || engine.calls.Load() != 0 {
		t.Fatalf("bad native result %+v, OCR calls %d", result, engine.calls.Load())
	}
	if result.Pages[0].Text != "  Native English spaces\n\n中文第二行" || result.Text != result.Pages[0].Text+"\n\n"+result.Pages[1].Text || !strings.Contains(result.Markdown, "## Page 2\n\n\\# next page") {
		t.Fatalf("spaces/paragraph/page drift: %+v", result)
	}
	raw, err := json.Marshal(result.Pages[0].Lines[0])
	if err != nil || !strings.Contains(string(raw), `"score":null`) || !strings.Contains(string(raw), `"box":null`) {
		t.Fatalf("native null fields %s err=%v", raw, err)
	}
	req := pdfRequest()
	req.ReturnBoxes = false
	without, err := svc.Parse(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(without.Pages[0].Lines[0])
	if strings.Contains(string(raw), `"box"`) || without.Text != result.Text || without.Markdown != result.Markdown {
		t.Fatalf("box serialization changed recognition: %s", raw)
	}
	files, _ := os.ReadDir(opts.TempDir)
	if len(files) != 0 {
		t.Fatalf("job temporary files leaked: %v", files)
	}
}

func TestNativePDFWholeDocumentFailure(t *testing.T) {
	for _, kind := range []string{"raster", "force", "encrypted", "invalid text", "invalid UTF8", "page order", "oversized", "page limit", "temporary cap", "backend failure", "image-only"} {
		t.Run(kind, func(t *testing.T) {
			backend := nativePDFStub()
			opts := DefaultPDFOptions()
			opts.TempDir = t.TempDir()
			limits := DefaultLimits()
			req := pdfRequest()
			expected := Unprocessable
			switch kind {
			case "raster":
				backend.info.Pages[1].HasRaster = true
			case "force":
				req.OCRMode = "force"
			case "encrypted":
				backend.info.Encrypted = true
			case "invalid text":
				backend.texts[1] = "bad \ufffd text"
			case "invalid UTF8":
				backend.texts[1] = "bad \xff text"
			case "page order":
				backend.info.Pages[1].Page = 3
			case "oversized":
				backend.info.Pages[0].WidthPoints = 1e100
				expected = TooLarge
			case "page limit":
				req.MaxPages = 1
				expected = TooLarge
			case "temporary cap":
				opts.MaxTempBytes = 1
				expected = TooLarge
			case "backend failure":
				backend.err = Fail(Unavailable, "missing tool", nil)
				expected = Unavailable
			case "image-only":
				req.ImageOnly = true
				expected = Unsupported
			}
			svc := NewServiceWithPDF(validEngine(), limits, backend, opts)
			defer svc.Close()
			result, err := svc.Parse(context.Background(), req)
			if KindOf(err) != expected || result.PageCount != 0 || len(result.Pages) != 0 {
				t.Fatalf("result=%+v error=%v kind=%s want=%s", result, err, KindOf(err), expected)
			}
			files, _ := os.ReadDir(opts.TempDir)
			if len(files) != 0 {
				t.Fatalf("temporary files leaked: %v", files)
			}
		})
	}
}

func TestNativePDFBlankAndOutlinedText(t *testing.T) {
	for _, white := range []bool{true, false} {
		t.Run(map[bool]string{true: "blank", false: "outlined"}[white], func(t *testing.T) {
			backend := nativePDFStub()
			backend.info.Pages[0].WidthPoints = 14.4
			backend.info.Pages[0].HeightPoints = 10.8
			backend.texts[0] = "\n"
			opts := DefaultPDFOptions()
			opts.TempDir = t.TempDir()
			backend.render = func(ctx context.Context, path string, page, dpi int, out string, max int64) error {
				return os.WriteFile(out, imageInput(t, white), 0600)
			}
			svc := NewServiceWithPDF(validEngine(), DefaultLimits(), backend, opts)
			defer svc.Close()
			result, err := svc.Parse(context.Background(), pdfRequest())
			if white {
				if err != nil || len(result.Pages) != 2 || result.Pages[0].Text != "" || result.Pages[0].Lines == nil || len(result.Pages[0].Lines) != 0 || !strings.Contains(result.Markdown, "## Page 1\n\n## Page 2") {
					t.Fatalf("blank page dropped: %+v err=%v", result, err)
				}
			} else if KindOf(err) != Unprocessable || result.PageCount != 0 {
				t.Fatalf("outlined text mistaken for blank: %+v err=%v", result, err)
			}
		})
	}
}

func TestNativePDFPrivateFilesAndRotation(t *testing.T) {
	backend := nativePDFStub()
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	backend.inspect = func(ctx context.Context, path string, max int) (PDFInfo, error) {
		if filepath.Base(path) != "input.pdf" || !strings.HasPrefix(filepath.Dir(path), opts.TempDir) || max != 20 {
			t.Errorf("unsafe path/options %s max=%d", path, max)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != string(pdfRequest().Data) {
			t.Errorf("input persistence %q %v", data, err)
		}
		info := backend.info
		info.Pages = append([]PDFPageInfo(nil), info.Pages...)
		info.Pages[0].Rotation = 90
		return info, nil
	}
	svc := NewServiceWithPDF(validEngine(), DefaultLimits(), backend, opts)
	defer svc.Close()
	result, err := svc.Parse(context.Background(), pdfRequest())
	if err != nil || result.Pages[0].Width != 500 || result.Pages[0].Height != 1778 {
		t.Fatalf("rotation pixel space %+v err=%v", result, err)
	}
}

func TestNativePDFAggregateOutputBounds(t *testing.T) {
	for _, large := range []string{strings.Repeat("x\n", 100001), strings.Repeat("x", 32<<20)} {
		backend := nativePDFStub()
		backend.texts[0] = large
		svc := NewServiceWithPDF(validEngine(), DefaultLimits(), backend, DefaultPDFOptions())
		defer svc.Close()
		result, err := svc.Parse(context.Background(), pdfRequest())
		if KindOf(err) != TooLarge || result.PageCount != 0 {
			t.Fatalf("unbounded native text accepted, bytes=%d pages=%d err=%v", len(large), result.PageCount, err)
		}
	}
}

func TestNativePDFRuntimeFailureChangesReadiness(t *testing.T) {
	backend := nativePDFStub()
	backend.err = Fail(Unavailable, "tool removed", nil)
	svc := NewServiceWithPDF(validEngine(), DefaultLimits(), backend, DefaultPDFOptions())
	defer svc.Close()
	if !svc.Ready() {
		t.Fatal("unexpected initial readiness")
	}
	_, err := svc.Parse(context.Background(), pdfRequest())
	if KindOf(err) != Unavailable || svc.Ready() {
		t.Fatalf("missing runtime dependency left false readiness: %v", err)
	}
}

func TestNativePDFCancellationAndCleanup(t *testing.T) {
	backend := nativePDFStub()
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	backend.inspect = func(ctx context.Context, path string, max int) (PDFInfo, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return PDFInfo{}, ctx.Err()
	}
	limits := DefaultLimits()
	limits.Timeout = 20 * time.Millisecond
	svc := NewServiceWithPDF(validEngine(), limits, backend, opts)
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
		t.Fatal("inspection did not start")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("inspection not canceled")
	}
	if job, err := svc.Acquire(context.Background()); err == nil {
		job.Close()
		t.Fatal("released slot before process reaped")
	} else if KindOf(err) != Busy {
		t.Fatal(err)
	}
	close(release)
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("PDF job did not finish")
	}
	files, _ := os.ReadDir(opts.TempDir)
	if len(files) != 0 {
		t.Fatalf("canceled job leaked files %v", files)
	}
	if !svc.Ready() {
		t.Fatal("ordinary deadline poisoned readiness")
	}
}

type cancelAfterPDFCheck struct {
	context.Context
	cancel context.CancelFunc
	once   sync.Once
	checks int
	at     int
}

func (c *cancelAfterPDFCheck) Err() error {
	err := c.Context.Err()
	c.checks++
	if c.checks == c.at {
		c.once.Do(c.cancel)
	}
	return err
}

func TestNativePDFFinalAssemblyObservesCancellation(t *testing.T) {
	for _, at := range []int{1, 2} {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		checked := &cancelAfterPDFCheck{Context: ctx, cancel: cancel, at: at}
		result, err := assembleNativePDFResult(checked, []Page{{Page: 1, Text: "Native text", Method: "text_layer"}}, time.Now())
		if !errors.Is(err, context.Canceled) || result.PageCount != 0 {
			t.Fatalf("canceled result assembly returned success: %+v err=%v", result, err)
		}
	}
}

func TestNativePDFControlOnlyTextIsNotBlank(t *testing.T) {
	for _, text := range []string{"\v\n", "\f\n", "\u0085\n"} {
		backend := nativePDFStub()
		backend.texts[0] = text
		backend.info.Pages[0].WidthPoints = 14.4
		backend.info.Pages[0].HeightPoints = 10.8
		backend.render = func(_ context.Context, _ string, _, _ int, out string, _ int64) error {
			return os.WriteFile(out, imageInput(t, true), 0600)
		}
		svc := NewServiceWithPDF(validEngine(), DefaultLimits(), backend, DefaultPDFOptions())
		result, err := svc.Parse(context.Background(), pdfRequest())
		_ = svc.Close()
		if KindOf(err) != Unprocessable || result.PageCount != 0 {
			t.Fatalf("abnormal controls accepted as blank: %q pages=%d err=%v", text, result.PageCount, err)
		}
	}
}
