package handler_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"ocr_api/internal/document"
	"ocr_api/internal/http/handler"
	"ocr_api/internal/http/router"
)

func tikaRouter(svc *document.Service) http.Handler {
	return router.New(handler.NewOCRHandler(&legacyStub{}), handler.NewDocumentHandler(svc))
}

func tikaRequest(data []byte, disposition string) *http.Request {
	r := httptest.NewRequest(http.MethodPut, "/tika", bytes.NewReader(data))
	r.Header.Set("Content-Type", "application/octet-stream")
	r.Header.Set("Accept", "text/plain")
	if disposition != "" {
		r.Header.Set("Content-Disposition", disposition)
	}
	return r
}

func tikaResponse(t *testing.T, r http.Handler, req *http.Request, status int, contentType string) string {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != status || w.Header().Get("Content-Type") != contentType {
		t.Fatalf("status=%d type=%q body=%q; want %d %q", w.Code, w.Header().Get("Content-Type"), w.Body.String(), status, contentType)
	}
	if bytes.HasPrefix(w.Body.Bytes(), []byte{0xef, 0xbb, 0xbf}) || json.Valid(w.Body.Bytes()) {
		t.Fatalf("response must be plain UTF-8, not BOM/JSON: %q", w.Body.String())
	}
	if status != 200 && (w.Body.Len() == 0 || strings.Contains(w.Body.String(), "secret")) {
		t.Fatalf("unsafe or empty error: %q", w.Body.String())
	}
	return w.Body.String()
}

func TestVersionReadiness(t *testing.T) {
	ready := document.NewService(&documentEngine{}, documentLimits())
	busyJob, err := ready.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer busyJob.Close()
	closed := document.NewService(&documentEngine{}, documentLimits())
	_ = closed.Close()
	for _, tc := range []struct {
		name   string
		svc    *document.Service
		status int
	}{
		{"nil", nil, 503},
		{"disabled", document.NewService(nil, documentLimits()), 503},
		{"busy is still ready", ready, 200},
		{"closed", closed, 503},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := tikaResponse(t, tikaRouter(tc.svc), httptest.NewRequest("GET", "/version", nil), tc.status, "text/plain; charset=utf-8")
			if tc.status == 200 && body != "4.0.0-ocr-api" {
				t.Fatalf("wrong protocol identifier %q", body)
			}
		})
	}
	// Legacy constructor callers also get the routes, but never false readiness.
	tikaResponse(t, router.New(handler.NewOCRHandler(&legacyStub{})), httptest.NewRequest("GET", "/version", nil), 503, "text/plain; charset=utf-8")
}

func TestTikaMatchesJSONMarkdown(t *testing.T) {
	score := .9
	box := document.Box{{0, 0}, {2, 0}, {2, 1}, {0, 1}}
	engine := &documentEngine{run: func(context.Context, *image.NRGBA) ([]document.Line, error) {
		return []document.Line{{Text: "# heading *literal* [link](x) \\ 中文", Box: &box, Score: &score}, {Text: "second line", Box: &box, Score: &score}}, nil
	}}
	r := tikaRouter(document.NewService(engine, documentLimits()))
	envelope := documentResponse(t, r, documentMultipart(t, documentPart{"file", "input.png", documentPNG(t)}), 200)
	var parsed document.Result
	if err := json.Unmarshal(envelope["data"], &parsed); err != nil {
		t.Fatal(err)
	}
	for _, disposition := range []string{"", `attachment; filename="input.pdf"`, `attachment; filename="../../secret.png"`, "attachment; filename=fallback.png; filename*=UTF-8''%E4%B8%AD%E6%96%87.png"} {
		body := tikaResponse(t, r, tikaRequest(documentPNG(t), disposition), 200, "text/markdown; charset=utf-8")
		if body != parsed.Markdown || !strings.Contains(body, `\# heading \*literal\*`) {
			t.Fatalf("Markdown drift/escaping: %q vs %q", body, parsed.Markdown)
		}
	}
	if engine.calls.Load() != 5 {
		t.Fatalf("Tika did not use the shared engine: %d", engine.calls.Load())
	}
	var jpegBody bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.SetNRGBA(0, 0, color.NRGBA{A: 255})
	if err := jpeg.Encode(&jpegBody, img, nil); err != nil {
		t.Fatal(err)
	}
	tikaResponse(t, r, tikaRequest(jpegBody.Bytes(), ""), 200, "text/markdown; charset=utf-8")
}

func TestTikaInputErrorsAndLimits(t *testing.T) {
	for _, tc := range []struct {
		name        string
		data        []byte
		disposition string
		status      int
	}{
		{"empty", nil, "", 400},
		{"pdf disguised as image", []byte("%PDF-1.7\n"), `attachment; filename="input.png"`, 415},
		{"gif", []byte("GIF89a"), "", 415},
		{"text", []byte("hello"), "", 415},
		{"corrupt png", []byte("\x89PNG\r\n\x1a\ninvalid"), "", 422},
		{"malformed disposition", documentPNG(t), `attachment; filename="bad`, 400},
		{"duplicate filename", documentPNG(t), `attachment; filename=a; filename=b`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tikaResponse(t, tikaRouter(document.NewService(&documentEngine{}, documentLimits())), tikaRequest(tc.data, tc.disposition), tc.status, "text/plain; charset=utf-8")
		})
	}
	for _, size := range []int{101, 201} {
		for _, chunked := range []bool{false, true} {
			t.Run(fmt.Sprintf("limit-%d-chunked-%t", size, chunked), func(t *testing.T) {
				limits := documentLimits()
				limits.MaxFileBytes, limits.MaxRequestBytes = 100, 200
				req := tikaRequest(bytes.Repeat([]byte{'x'}, size), "")
				if chunked {
					req.ContentLength = -1
				}
				tikaResponse(t, tikaRouter(document.NewService(&documentEngine{}, limits)), req, 413, "text/plain; charset=utf-8")
			})
		}
	}
}

func TestTikaErrorMapping(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{document.Fail(document.Unprocessable, "C:/secret/model", nil), 422},
		{document.Fail(document.Unavailable, "C:/secret/model", nil), 503},
		{errors.New("C:/secret/model"), 500},
		{context.DeadlineExceeded, 504},
		{context.Canceled, 408},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			engine := &documentEngine{run: func(context.Context, *image.NRGBA) ([]document.Line, error) { return nil, tc.err }}
			tikaResponse(t, tikaRouter(document.NewService(engine, documentLimits())), tikaRequest(documentPNG(t), ""), tc.status, "text/plain; charset=utf-8")
		})
	}
}

func TestTikaInternalFailureLoggedButNotReturned(t *testing.T) {
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(previous)
	engine := &documentEngine{run: func(context.Context, *image.NRGBA) ([]document.Line, error) {
		return nil, document.Fail(document.Internal, "", errors.New("C:/secret/model: native call failed"))
	}}
	response := tikaResponse(t, tikaRouter(document.NewService(engine, documentLimits())), tikaRequest(documentPNG(t), ""), 500, "text/plain; charset=utf-8")
	if !strings.Contains(logs.String(), "C:/secret/model: native call failed") || !strings.Contains(logs.String(), "internal") {
		t.Fatalf("internal cause missing from server log: %q (response %q)", logs.String(), response)
	}
}

func TestTikaSharesAdmissionWithJSON(t *testing.T) {
	svc := document.NewService(&documentEngine{}, documentLimits())
	job, err := svc.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	r := tikaRouter(svc)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, tikaRequest(documentPNG(t), ""))
	if w.Code != 429 || w.Header().Get("Retry-After") != "1" || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("busy response: %d %v %s", w.Code, w.Header(), w.Body.String())
	}
	documentResponse(t, r, documentMultipart(t, documentPart{"file", "a.png", documentPNG(t)}), 429)
	tikaResponse(t, r, httptest.NewRequest("GET", "/version", nil), 200, "text/plain; charset=utf-8")
	job.Close()
	tikaResponse(t, r, tikaRequest(documentPNG(t), ""), 200, "text/markdown; charset=utf-8")
}

func TestTikaSlowTCPUploadDeadline(t *testing.T) {
	l := documentLimits()
	l.Timeout = 50 * time.Millisecond
	svc := document.NewService(&documentEngine{}, l)
	server := httptest.NewServer(tikaRouter(svc))
	defer server.Close()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	_, err = io.WriteString(conn, "PUT /tika HTTP/1.1\r\nHost: test\r\nContent-Type: application/octet-stream\r\nContent-Length: 1024\r\n\r\nx")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 504 || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatalf("status=%d body=%q err=%v", resp.StatusCode, body, err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		next, err := svc.Acquire(context.Background())
		if err == nil {
			next.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slow upload retained admission")
		}
		time.Sleep(time.Millisecond)
	}
}

type timeoutCanceledTikaBody struct{ cancel context.CancelFunc }

func (b *timeoutCanceledTikaBody) Read([]byte) (int, error) {
	// Hold the only P briefly so socket-side cancellation wins before the
	// context timer callback, even though the job's deadline has already passed.
	until := time.Now().Add(3 * time.Millisecond)
	for time.Now().Before(until) {
	}
	b.cancel()
	return 0, &net.DNSError{Err: "read deadline", IsTimeout: true}
}
func (*timeoutCanceledTikaBody) Close() error { return nil }

func TestTikaElapsedDeadlineWinsSocketCancellation(t *testing.T) {
	previous := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(previous)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l := documentLimits()
	l.Timeout = time.Millisecond
	req := httptest.NewRequest("PUT", "/tika", &timeoutCanceledTikaBody{cancel: cancel}).WithContext(ctx)
	tikaResponse(t, tikaRouter(document.NewService(&documentEngine{}, l)), req, 504, "text/plain; charset=utf-8")
}

func TestTikaCancelDuringUpload(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &cancelDocumentBody{reader: reader, started: make(chan struct{})}
	req := httptest.NewRequest("PUT", "/tika", body).WithContext(ctx)
	svc := document.NewService(&documentEngine{}, documentLimits())
	r := tikaRouter(svc)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { w := httptest.NewRecorder(); r.ServeHTTP(w, req); done <- w }()
	select {
	case <-body.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upload did not start")
	}
	cancel()
	select {
	case w := <-done:
		if w.Code != 408 || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Fatalf("cancel response %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not interrupt raw upload")
	}
	job, err := svc.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	job.Close()
}

func TestTikaCancellationRetainsNativeSlot(t *testing.T) {
	started, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	engine := &documentEngine{run: func(ctx context.Context, _ *image.NRGBA) ([]document.Line, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		return nil, ctx.Err()
	}}
	svc := document.NewService(engine, documentLimits())
	r := tikaRouter(svc)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req := tikaRequest(documentPNG(t), "").WithContext(ctx)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { w := httptest.NewRecorder(); r.ServeHTTP(w, req); done <- w }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("engine did not start")
	}
	cancel()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("engine did not receive cancellation")
	}
	select {
	case <-done:
		t.Fatal("native work detached")
	default:
	}
	job, err := svc.Acquire(context.Background())
	if err == nil {
		job.Close()
		t.Fatal("native slot released before engine returned")
	}
	if document.KindOf(err) != document.Busy {
		t.Fatal(err)
	}
	tikaResponse(t, r, httptest.NewRequest("GET", "/version", nil), 200, "text/plain; charset=utf-8")
	close(release)
	select {
	case w := <-done:
		if w.Code != 408 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not finish")
	}
	job, err = svc.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	job.Close()
}

func TestTikaRejectedTCPUploads(t *testing.T) {
	imageData, err := os.ReadFile("../../../testdata/document/images/mixed.png")
	if err != nil {
		t.Fatal(err)
	}
	l := document.DefaultLimits()
	busy := document.NewService(&documentEngine{}, l)
	job, err := busy.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	for _, tc := range []struct {
		svc    *document.Service
		status int
	}{
		{document.NewService(nil, l), 503}, {busy, 429}, {document.NewService(&documentEngine{}, l), 413},
	} {
		for _, stalled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d-stalled-%t", tc.status, stalled), func(t *testing.T) {
				server := httptest.NewServer(tikaRouter(tc.svc))
				defer server.Close()
				conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
				if err != nil {
					t.Fatal(err)
				}
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
				length := int64(len(imageData))
				if tc.status == 413 {
					length = l.MaxRequestBytes + 1
				}
				if _, err := fmt.Fprintf(conn, "PUT /tika HTTP/1.1\r\nHost: test\r\nContent-Length: %d\r\n\r\n", length); err != nil {
					t.Fatal(err)
				}
				data := imageData
				if stalled {
					data = data[:1]
				}
				for len(data) > 0 {
					n, err := conn.Write(data[:min(1024, len(data))])
					if err != nil {
						t.Fatalf("normal client reset before rejection: %v", err)
					}
					data = data[n:]
					if !stalled {
						time.Sleep(time.Millisecond)
					}
				}
				resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				if err != nil || resp.StatusCode != tc.status || resp.Header.Get("Content-Type") != "text/plain; charset=utf-8" || len(body) == 0 || json.Valid(body) {
					t.Fatalf("rejection status=%d body=%q err=%v", resp.StatusCode, body, err)
				}
			})
		}
	}
}
