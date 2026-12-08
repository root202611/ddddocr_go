package handler_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"ocr_api/internal/document"
	"ocr_api/internal/http/handler"
	"ocr_api/internal/http/router"
)

func taskRecords(t *testing.T, logs string) []map[string]interface{} {
	t.Helper()
	var records []map[string]interface{}
	for _, line := range strings.Split(logs, "\n") {
		_, payload, ok := strings.Cut(line, "document_task ")
		if !ok {
			continue
		}
		var record map[string]interface{}
		if err := json.Unmarshal([]byte(payload), &record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	return records
}

func TestResourceTaskLogsAndPrivacy(t *testing.T) {
	var logs bytes.Buffer
	previous, output, errors := log.Writer(), gin.DefaultWriter, gin.DefaultErrorWriter
	log.SetOutput(&logs)
	gin.DefaultWriter, gin.DefaultErrorWriter = &logs, &logs
	defer func() { log.SetOutput(previous); gin.DefaultWriter, gin.DefaultErrorWriter = output, errors }()
	svc := document.NewServiceWithPDF(&documentEngine{}, documentLimits(), &handlerPDFBackend{renderErr: document.Fail(document.Unprocessable, "bad page", nil), raster: true}, document.DefaultPDFOptions())
	defer svc.Close()
	r := router.New(handler.NewOCRHandler(&legacyStub{}), handler.NewDocumentHandler(svc))
	requests := []*http.Request{
		documentMultipart(t, documentPart{"file", "PRIVATE_FILENAME.png", documentPNG(t)}),
		tikaRequest(documentPNG(t), ""),
		tikaRequest([]byte("%PDF-1.7\nprivate"), ""),
		tikaRequest(nil, ""),
	}
	ids := map[string]bool{}
	for i, req := range requests {
		req.URL.RawQuery = "image=PRIVATE_BASE64_QUERY&text=PRIVATE_TEXT_QUERY"
		req.Header.Set("X-Request-ID", "PRIVATE_CLIENT_ID")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		want := []int{200, 200, 422, 400}[i]
		if w.Code != want {
			t.Fatalf("status %d want %d", w.Code, want)
		}
		id := w.Header().Get("X-Request-ID")
		if id == "" || ids[id] || id == "PRIVATE_CLIENT_ID" {
			t.Fatalf("invalid server task id %q", id)
		}
		ids[id] = true
	}
	records := taskRecords(t, logs.String())
	if len(records) != 4 {
		t.Fatalf("want 4 completion records: %s", logs.String())
	}
	for i, record := range records {
		if !ids[record["task_id"].(string)] || record["status"] != float64([]int{200, 200, 422, 400}[i]) || record["format"] != []string{"png", "png", "pdf", "unknown"}[i] || record["pages"] != float64([]int{1, 1, 2, 0}[i]) || record["kind"] != []string{"success", "success", "unprocessable", "invalid_input"}[i] {
			t.Fatalf("invalid completion metadata: %#v", record)
		}
		if _, ok := record["duration_ms"].(float64); !ok {
			t.Fatal("missing duration")
		}
	}
	for _, secret := range []string{"PRIVATE_", "first line", "second line", "Native Chinese", "%PDF-1.7"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("private input/result leaked: %s", logs.String())
		}
	}
}

func TestResourceParserAndPanicLogsAreSafe(t *testing.T) {
	var logs bytes.Buffer
	previous, output, errors := log.Writer(), gin.DefaultWriter, gin.DefaultErrorWriter
	log.SetOutput(&logs)
	gin.DefaultWriter, gin.DefaultErrorWriter = &logs, &logs
	defer func() { log.SetOutput(previous); gin.DefaultWriter, gin.DefaultErrorWriter = output, errors }()
	engine := &documentEngine{run: func(context.Context, *image.NRGBA) ([]document.Line, error) { panic("PRIVATE_PANIC_RECOGNIZED_TEXT") }}
	svc := document.NewService(engine, documentLimits())
	defer svc.Close()
	r := router.New(handler.NewOCRHandler(&legacyStub{}), handler.NewDocumentHandler(svc))
	req := documentForm(map[string][]string{"image": {"%PRIVATE_URL_ESCAPE"}})
	req.Body = io.NopCloser(strings.NewReader("image=%PRIVATE_URL_ESCAPE"))
	req.ContentLength = -1
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	for _, req := range []*http.Request{documentMultipart(t, documentPart{"file", "private.png", documentPNG(t)}), tikaRequest(documentPNG(t), "")} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != 500 || strings.Contains(w.Body.String(), "PRIVATE_") {
			t.Fatalf("unsafe panic response %d %s", w.Code, w.Body.String())
		}
	}
	if strings.Contains(logs.String(), "PRIVATE_") || strings.Contains(logs.String(), "%PR") {
		t.Fatalf("private error leaked: %s", logs.String())
	}
	if len(taskRecords(t, logs.String())) != 3 {
		t.Fatalf("missing failure records %s", logs.String())
	}
	job, err := svc.Acquire(context.Background())
	if err != nil {
		t.Fatalf("panic leaked slot: %v", err)
	}
	job.Close()
}

type resourcePDFBackend struct {
	handlerPDFBackend
	render func(context.Context, string, int, int, string, int64) error
}

func (*resourcePDFBackend) Inspect(context.Context, string, int) (document.PDFInfo, error) {
	return document.PDFInfo{Pages: []document.PDFPageInfo{
		{Page: 1, WidthPoints: 14.4, HeightPoints: 10.8, HasRaster: true},
		{Page: 2, WidthPoints: 14.4, HeightPoints: 10.8, HasRaster: true},
		{Page: 3, WidthPoints: 14.4, HeightPoints: 10.8, HasRaster: true},
	}}, nil
}

func (b *resourcePDFBackend) RenderPage(ctx context.Context, path string, page, dpi int, out string, max int64) error {
	return b.render(ctx, path, page, dpi, out, max)
}

func TestResourceBothRoutesDisconnectAndDeadlineStopPDF(t *testing.T) {
	for _, route := range []string{"json", "tika"} {
		for _, stage := range []string{"render", "inference"} {
			for _, trigger := range []string{"disconnect", "deadline"} {
				t.Run(route+"/"+stage+"/"+trigger, func(t *testing.T) {
					entered, canceled, release, finished := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
					var renders atomic.Int32
					backend := &resourcePDFBackend{}
					backend.render = func(ctx context.Context, path string, page, dpi int, out string, max int64) error {
						renders.Add(1)
						if stage == "render" {
							close(entered)
							<-ctx.Done()
							close(canceled)
							<-release
							return ctx.Err()
						}
						return backend.handlerPDFBackend.RenderPage(ctx, path, page, dpi, out, max)
					}
					engine := &documentEngine{}
					if stage == "inference" {
						engine.run = func(ctx context.Context, _ *image.NRGBA) ([]document.Line, error) {
							close(entered)
							<-ctx.Done()
							close(canceled)
							<-release
							return nil, ctx.Err()
						}
					}
					limits := documentLimits()
					if trigger == "deadline" {
						limits.Timeout = 80 * time.Millisecond
					}
					opts := document.DefaultPDFOptions()
					opts.TempDir = t.TempDir()
					svc := document.NewServiceWithPDF(engine, limits, backend, opts)
					defer func() {
						select {
						case <-release:
						default:
							close(release)
						}
						_ = svc.Close()
					}()
					r := router.New(handler.NewOCRHandler(&legacyStub{text: "legacy ready"}), handler.NewDocumentHandler(svc))
					observed := http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { defer close(finished); r.ServeHTTP(w, req) })
					server := httptest.NewServer(observed)
					defer func() {
						// Unblock the native substitute before waiting for HTTP shutdown,
						// including when an assertion fails before the normal release.
						select {
						case <-release:
						default:
							close(release)
						}
						server.Close()
					}()
					data := []byte("%PDF-1.7\nprivate")
					req := tikaRequest(data, "")
					if route == "json" {
						req = documentMultipart(t, documentPart{"file", "test.pdf", data})
					}
					body, err := io.ReadAll(req.Body)
					if err != nil {
						t.Fatal(err)
					}
					conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
					if err != nil {
						t.Fatal(err)
					}
					defer conn.Close()
					_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
					_, err = fmt.Fprintf(conn, "%s %s HTTP/1.1\r\nHost: test\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n%s", req.Method, req.URL.Path, req.Header.Get("Content-Type"), len(body), body)
					if err != nil {
						t.Fatal(err)
					}
					select {
					case <-entered:
					case <-time.After(2 * time.Second):
						t.Fatal("PDF work not entered")
					}
					if trigger == "disconnect" {
						_ = conn.Close()
					}
					select {
					case <-canceled:
					case <-time.After(2 * time.Second):
						t.Fatal("cancellation not delivered to work")
					}
					// Synchronous native work must retain its slot even after cancellation.
					for _, req := range []*http.Request{tikaRequest(data, ""), documentMultipart(t, documentPart{"file", "test.pdf", data})} {
						w := httptest.NewRecorder()
						r.ServeHTTP(w, req)
						if w.Code != 429 || w.Header().Get("Retry-After") != "1" {
							t.Fatalf("native slot escaped: %d", w.Code)
						}
					}
					for _, path := range []string{"/health", "/version"} {
						w := httptest.NewRecorder()
						r.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
						if w.Code != 200 {
							t.Fatalf("busy service blocked %s: %d", path, w.Code)
						}
					}
					old := documentMultipart(t, documentPart{"file", "old.png", documentPNG(t)})
					old.URL.Path = "/ocr"
					w := httptest.NewRecorder()
					r.ServeHTTP(w, old)
					if w.Code != 200 || !strings.Contains(w.Body.String(), "legacy ready") {
						t.Fatalf("old OCR blocked: %d %s", w.Code, w.Body.String())
					}
					files, err := filepath.Glob(filepath.Join(opts.TempDir, "*", "*.png"))
					if err != nil || len(files) != 0 {
						t.Fatalf("raster retained during work: %v %v", files, err)
					}
					close(release)
					if trigger == "deadline" {
						response, err := http.ReadResponse(bufio.NewReader(conn), nil)
						if err != nil {
							t.Fatal(err)
						}
						_, _ = io.Copy(io.Discard, response.Body)
						response.Body.Close()
						if response.StatusCode != 504 {
							t.Fatalf("deadline status %d", response.StatusCode)
						}
					}
					select {
					case <-finished:
					case <-time.After(2 * time.Second):
						t.Fatal("work did not finish")
					}
					if renders.Load() != 1 {
						t.Fatalf("later pages rendered: %d", renders.Load())
					}
					files, err = filepath.Glob(filepath.Join(opts.TempDir, "*"))
					if err != nil || len(files) != 0 {
						t.Fatalf("workspace leak: %v %v", files, err)
					}
					job, err := svc.Acquire(context.Background())
					if err != nil {
						t.Fatal(err)
					}
					job.Close()
				})
			}
		}
	}
}

func TestResourceBothRoutesPDFLimits(t *testing.T) {
	for _, limit := range []string{"pixels", "pages", "temporary"} {
		for _, route := range []string{"json", "tika"} {
			t.Run(limit+"/"+route, func(t *testing.T) {
				limits := documentLimits()
				opts := document.DefaultPDFOptions()
				opts.TempDir = t.TempDir()
				if limit == "pixels" {
					limits.MaxImagePixels = 5
				}
				if limit == "pages" {
					limits.MaxPages = 1
				}
				data := []byte("%PDF-1.7\nexample")
				if limit == "temporary" {
					opts.MaxTempBytes = int64(len(data)) + 1
				}
				svc := document.NewServiceWithPDF(&documentEngine{}, limits, &handlerPDFBackend{raster: true}, opts)
				defer svc.Close()
				r := tikaRouter(svc)
				req := tikaRequest(data, "")
				if route == "json" {
					req = documentMultipart(t, documentPart{"file", "test.pdf", data})
				}
				w := httptest.NewRecorder()
				r.ServeHTTP(w, req)
				if w.Code != 413 {
					t.Fatalf("%s limit bypassed: %d %s", limit, w.Code, w.Body.String())
				}
				files, err := os.ReadDir(opts.TempDir)
				if err != nil || len(files) != 0 {
					t.Fatalf("limit failure leaked temp: %v %v", files, err)
				}
				job, err := svc.Acquire(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				job.Close()
			})
		}
	}
}
