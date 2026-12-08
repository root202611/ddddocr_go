package handler_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"ocr_api/internal/document"
	"ocr_api/internal/http/handler"
)

type documentEngine struct {
	run   func(context.Context, *image.NRGBA) ([]document.Line, error)
	calls atomic.Int32
}

func (e *documentEngine) Recognize(ctx context.Context, img *image.NRGBA) ([]document.Line, error) {
	e.calls.Add(1)
	if e.run != nil {
		return e.run(ctx, img)
	}
	score := .93
	secondScore := .84
	box := document.Box{{0, 0}, {2, 0}, {2, 1}, {0, 1}}
	return []document.Line{{Text: "first line", Score: &score, Box: &box}, {Text: "second line", Score: &secondScore, Box: &box}}, nil
}
func (*documentEngine) Close() error { return nil }

func documentLimits() document.Limits {
	l := document.DefaultLimits()
	l.MaxFileBytes, l.MaxRequestBytes, l.MaxImagePixels = 4096, 16384, 10000
	l.MaxPages, l.Concurrency, l.Timeout = 3, 1, 5*time.Second
	return l
}

func documentRouter(svc *document.Service) *gin.Engine {
	r := gin.New()
	r.MaxMultipartMemory = 1 // A spill threshold is deliberately not an upload limit.
	r.POST("/ocr/document", handler.NewDocumentHandler(svc).Document)
	return r
}

func documentPNG(t *testing.T) []byte {
	t.Helper()
	var b bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	img.SetNRGBA(0, 0, color.NRGBA{A: 255})
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type documentPart struct {
	name, filename string
	data           []byte
}

func documentMultipart(t *testing.T, parts ...documentPart) *http.Request {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	for _, p := range parts {
		var dst io.Writer
		var err error
		if p.filename != "" {
			dst, err = w.CreateFormFile(p.name, p.filename)
		} else {
			dst, err = w.CreateFormField(p.name)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err = dst.Write(p.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/ocr/document", &b)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

func documentForm(values url.Values) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/ocr/document", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return req
}

func documentResponse(t *testing.T, r http.Handler, req *http.Request, status int) map[string]json.RawMessage {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if string(envelope["code"]) != fmt.Sprint(status) {
		t.Fatalf("code mismatch: %s", w.Body.String())
	}
	if status != http.StatusOK && string(envelope["data"]) != "null" {
		t.Fatalf("error data must be null: %s", w.Body.String())
	}
	return envelope
}

func TestDocumentInputsAndResult(t *testing.T) {
	pngData := documentPNG(t)
	img, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		t.Fatal(err)
	}
	var jpegData bytes.Buffer
	if err := jpeg.Encode(&jpegData, img, nil); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(pngData)
	for _, tc := range []struct {
		name  string
		req   func() *http.Request
		boxes bool
	}{
		{"file magic overrides extension", func() *http.Request { return documentMultipart(t, documentPart{"file", "wrong.pdf", pngData}) }, false},
		{"JPEG magic overrides PNG extension", func() *http.Request { return documentMultipart(t, documentPart{"file", "wrong.png", jpegData.Bytes()}) }, false},
		{"urlencoded base64", func() *http.Request { return documentForm(url.Values{"image": {b64}}) }, false},
		{"multipart base64", func() *http.Request { return documentMultipart(t, documentPart{"image", "", []byte(b64)}) }, false},
		{"data URL boxes", func() *http.Request {
			return documentForm(url.Values{"image": {"data:image/jpeg;base64," + b64}, "return_boxes": {"true"}, "ocr_mode": {"force"}, "max_pages": {"2"}})
		}, true},
		{"explicit no boxes", func() *http.Request {
			return documentForm(url.Values{"image": {b64}, "return_boxes": {"false"}, "ocr_mode": {"auto"}})
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := &documentEngine{}
			env := documentResponse(t, documentRouter(document.NewService(e, documentLimits())), tc.req(), 200)
			if string(env["message"]) != `"Success"` {
				t.Fatalf("message: %s", env["message"])
			}
			var result document.Result
			if err := json.Unmarshal(env["data"], &result); err != nil {
				t.Fatal(err)
			}
			if e.calls.Load() != 1 || result.PageCount != 1 || len(result.Pages) != 1 || len(result.Pages[0].Lines) != 2 {
				t.Fatalf("result: %s", env["data"])
			}
			lines := result.Pages[0].Lines
			if lines[0].Text != "first line" || lines[1].Text != "second line" || lines[0].Score == nil || *lines[0].Score != .93 || lines[1].Score == nil || *lines[1].Score != .84 {
				t.Fatalf("lines/scores changed: %s", env["data"])
			}
			if strings.Contains(string(env["data"]), `"box"`) != tc.boxes {
				t.Fatalf("box policy: %s", env["data"])
			}
		})
	}
}

func TestDocumentValidation(t *testing.T) {
	pngData := documentPNG(t)
	b64 := base64.StdEncoding.EncodeToString(pngData)
	for _, tc := range []struct {
		name   string
		req    func() *http.Request
		status int
	}{
		{"missing", func() *http.Request { return documentForm(nil) }, 400},
		{"empty", func() *http.Request { return documentForm(url.Values{"image": {""}}) }, 400},
		{"both even empty", func() *http.Request {
			return documentMultipart(t, documentPart{"file", "x.png", pngData}, documentPart{"image", "", nil})
		}, 400},
		{"duplicate image", func() *http.Request { return documentForm(url.Values{"image": {b64, b64}}) }, 400},
		{"duplicate file", func() *http.Request {
			return documentMultipart(t, documentPart{"file", "x.png", pngData}, documentPart{"file", "y.png", pngData})
		}, 400},
		{"bad base64", func() *http.Request { return documentForm(url.Values{"image": {"%%%"}}) }, 400},
		{"bad data URL", func() *http.Request { return documentForm(url.Values{"image": {"data:image/png," + b64}}) }, 400},
		{"json disallowed", func() *http.Request {
			req := httptest.NewRequest("POST", "/ocr/document", strings.NewReader(`{"image":"`+b64+`"}`))
			req.Header.Set("Content-Type", "application/json")
			return req
		}, 400},
		{"PDF", func() *http.Request { return documentMultipart(t, documentPart{"file", "x.png", []byte("%PDF-1.7\n")}) }, 415},
		{"other magic", func() *http.Request { return documentMultipart(t, documentPart{"file", "x.png", []byte("GIF89a")}) }, 415},
		{"malformed PNG", func() *http.Request {
			return documentMultipart(t, documentPart{"file", "x.png", []byte("\x89PNG\r\n\x1a\ncorrupt")})
		}, 422},
	} {
		t.Run(tc.name, func(t *testing.T) {
			documentResponse(t, documentRouter(document.NewService(&documentEngine{}, documentLimits())), tc.req(), tc.status)
		})
	}
	for key, values := range map[string][]string{"max_pages": {"0", "-1", "4", "x", "1.5", ""}, "return_boxes": {"TRUE", "1", "yes", ""}, "ocr_mode": {"AUTO", "invalid", ""}} {
		for _, value := range values {
			t.Run(key+"="+value, func(t *testing.T) {
				documentResponse(t, documentRouter(document.NewService(&documentEngine{}, documentLimits())), documentForm(url.Values{"image": {b64}, key: {value}}), 400)
			})
		}
	}
	documentResponse(t, documentRouter(document.NewService(&documentEngine{}, documentLimits())), documentForm(url.Values{"image": {b64}, "return_boxes": {"true", "false"}}), 400)
}

func TestDocumentSizeLimitsAndCleanup(t *testing.T) {
	pngData := documentPNG(t)
	for _, input := range []string{"file", "base64", "data URL"} {
		for _, delta := range []int64{0, -1} {
			t.Run(fmt.Sprintf("%s limit delta %d", input, delta), func(t *testing.T) {
				l := documentLimits()
				l.MaxFileBytes = int64(len(pngData)) + delta
				var req *http.Request
				if input == "file" {
					req = documentMultipart(t, documentPart{"file", "x.png", pngData})
				} else {
					encoded := base64.StdEncoding.EncodeToString(pngData)
					if input == "data URL" {
						encoded = "data:image/png;base64," + encoded
					}
					req = documentForm(url.Values{"image": {encoded}})
				}
				want := 200
				if delta < 0 {
					want = 413
				}
				documentResponse(t, documentRouter(document.NewService(&documentEngine{}, l)), req, want)
			})
		}
	}
	for _, knownLength := range []bool{false, true} {
		t.Run(fmt.Sprint("raw size known=", knownLength), func(t *testing.T) {
			l := documentLimits()
			l.MaxRequestBytes = 32
			l.MaxFileBytes = 32
			req := documentForm(url.Values{"image": {base64.StdEncoding.EncodeToString(pngData)}})
			if !knownLength {
				req.ContentLength = -1
			}
			documentResponse(t, documentRouter(document.NewService(&documentEngine{}, l)), req, 413)
		})
	}
	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMPDIR", tmp)
	for _, valid := range []bool{true, false} {
		parts := []documentPart{{"file", "x.png", pngData}}
		want := 200
		if !valid {
			parts = append(parts, documentPart{"return_boxes", "", []byte("bad")})
			want = 400
		}
		documentResponse(t, documentRouter(document.NewService(&documentEngine{}, documentLimits())), documentMultipart(t, parts...), want)
	}
	entries, err := os.ReadDir(tmp)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary uploads leaked: %v %v", entries, err)
	}
}

type observedDocumentBody struct{ reads atomic.Int32 }

func (b *observedDocumentBody) Read([]byte) (int, error) {
	b.reads.Add(1)
	return 0, errors.New("must not read rejected upload")
}
func (*observedDocumentBody) Close() error { return nil }

func TestDocumentAdmissionBeforeRead(t *testing.T) {
	l := documentLimits()
	busy := document.NewService(&documentEngine{}, l)
	job, err := busy.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	for _, tc := range []struct {
		name   string
		svc    *document.Service
		status int
	}{{"disabled", document.NewService(nil, l), 503}, {"busy", busy, 429}} {
		t.Run(tc.name, func(t *testing.T) {
			body := &observedDocumentBody{}
			req := httptest.NewRequest("POST", "/ocr/document", body)
			w := httptest.NewRecorder()
			documentRouter(tc.svc).ServeHTTP(w, req)
			if w.Code != tc.status || body.reads.Load() != 0 {
				t.Fatalf("status %d, reads %d: %s", w.Code, body.reads.Load(), w.Body.String())
			}
			if tc.status == 429 && w.Header().Get("Retry-After") == "" {
				t.Fatal("missing Retry-After")
			}
		})
	}
}

func TestDocumentErrorMappingAndSafeMessages(t *testing.T) {
	for _, tc := range []struct {
		kind   document.Kind
		status int
	}{{document.InvalidInput, 400}, {document.TooLarge, 413}, {document.Unsupported, 415}, {document.Unprocessable, 422}, {document.Busy, 429}, {document.Unavailable, 503}, {document.Timeout, 504}, {document.Canceled, 408}, {document.Internal, 500}} {
		t.Run(string(tc.kind), func(t *testing.T) {
			e := &documentEngine{run: func(context.Context, *image.NRGBA) ([]document.Line, error) {
				return nil, document.Fail(tc.kind, `C:\private\models\secret.onnx`, nil)
			}}
			env := documentResponse(t, documentRouter(document.NewService(e, documentLimits())), documentMultipart(t, documentPart{"file", "x.png", documentPNG(t)}), tc.status)
			if strings.Contains(string(env["message"]), "private") {
				t.Fatalf("path exposed: %s", env["message"])
			}
		})
	}
}

func TestDocumentCancellationAndSynchronousEngine(t *testing.T) {
	l := documentLimits()
	svc := document.NewService(&documentEngine{}, l)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := documentMultipart(t, documentPart{"file", "x.png", documentPNG(t)}).WithContext(ctx)
	documentResponse(t, documentRouter(svc), req, 408)
	job, err := svc.Acquire(context.Background())
	if err != nil {
		t.Fatalf("canceled request leaked admission: %v", err)
	}
	job.Close()

	started, expired, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	e := &documentEngine{run: func(ctx context.Context, _ *image.NRGBA) ([]document.Line, error) {
		close(started)
		<-ctx.Done()
		close(expired)
		<-release
		return nil, context.DeadlineExceeded
	}}
	l.Timeout = 100 * time.Millisecond
	svc = document.NewService(e, l)
	r := documentRouter(svc)
	finished := make(chan *httptest.ResponseRecorder, 1)
	request := documentMultipart(t, documentPart{"file", "x.png", documentPNG(t)})
	go func() { w := httptest.NewRecorder(); r.ServeHTTP(w, request); finished <- w }()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("engine not started")
	}
	select {
	case <-expired:
	case <-time.After(2 * time.Second):
		t.Fatal("job budget did not expire")
	}
	select {
	case <-finished:
		t.Fatal("released slot while engine still running")
	default:
	}
	if j, err := svc.Acquire(context.Background()); err == nil {
		j.Close()
		t.Fatal("slot released early")
	} else if document.KindOf(err) != document.Busy {
		t.Fatal(err)
	}
	close(release)
	select {
	case w := <-finished:
		if w.Code != 504 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("handler did not finish")
	}
	j, err := svc.Acquire(context.Background())
	if err != nil {
		t.Fatalf("engine completion leaked admission: %v", err)
	}
	j.Close()
}

func TestDocumentSlowTCPUploadDeadline(t *testing.T) {
	l := documentLimits()
	l.Timeout = 100 * time.Millisecond
	svc := document.NewService(&documentEngine{}, l)
	server := httptest.NewServer(documentRouter(svc))
	defer server.Close()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	_, err = fmt.Fprintf(conn, "POST /ocr/document HTTP/1.1\r\nHost: test\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: 100\r\nConnection: close\r\n\r\nimage=")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no prompt HTTP response to stalled upload: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 504 || time.Since(start) >= 2*time.Second {
		t.Fatalf("status %d after %v", resp.StatusCode, time.Since(start))
	}
	if _, err := io.ReadAll(resp.Body); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		job, err := svc.Acquire(context.Background())
		if err == nil {
			job.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("slow upload leaked admission: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDocumentUnknownLengthMultipartRawLimit(t *testing.T) {
	for _, epilogue := range []bool{false, true} {
		t.Run(fmt.Sprint("epilogue=", epilogue), func(t *testing.T) {
			req := documentMultipart(t, documentPart{"file", "x.png", documentPNG(t)})
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			l := documentLimits()
			l.MaxFileBytes = int64(len(documentPNG(t)))
			if epilogue {
				l.MaxRequestBytes = int64(len(body))
				body = append(body, bytes.Repeat([]byte("ignored MIME epilogue"), 500)...)
			} else {
				l.MaxRequestBytes = int64(len(body) - 1)
			}
			req.Body = io.NopCloser(bytes.NewReader(body))
			req.ContentLength = -1
			documentResponse(t, documentRouter(document.NewService(&documentEngine{}, l)), req, 413)
		})
	}
}

type cancelDocumentBody struct {
	reader  *io.PipeReader
	started chan struct{}
	once    atomic.Bool
}

func (b *cancelDocumentBody) Read(p []byte) (int, error) {
	if b.once.CompareAndSwap(false, true) {
		close(b.started)
	}
	return b.reader.Read(p)
}
func (b *cancelDocumentBody) Close() error { return b.reader.Close() }

func TestDocumentCancelDuringUpload(t *testing.T) {
	reader, writer := io.Pipe()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	body := &cancelDocumentBody{reader: reader, started: make(chan struct{})}
	req := httptest.NewRequest("POST", "/ocr/document", body).WithContext(ctx)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	svc := document.NewService(&documentEngine{}, documentLimits())
	r := documentRouter(svc)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { w := httptest.NewRecorder(); r.ServeHTTP(w, req); done <- w }()
	select {
	case <-body.started:
	case <-time.After(2 * time.Second):
		t.Fatal("upload reader did not start")
	}
	cancel()
	select {
	case w := <-done:
		if w.Code != 408 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not interrupt upload")
	}
	job, err := svc.Acquire(context.Background())
	if err != nil {
		t.Fatalf("canceled upload leaked admission: %v", err)
	}
	job.Close()
}

func TestDocumentMalformedMultipartIsBadRequest(t *testing.T) {
	for _, body := range []string{"not a MIME boundary", "--broken\r\nContent-Disposition: form-data; name=\"extra\"\r\n\r\ntruncated"} {
		req := httptest.NewRequest("POST", "/ocr/document", strings.NewReader(body))
		req.Header.Set("Content-Type", "multipart/form-data; boundary=broken")
		documentResponse(t, documentRouter(document.NewService(&documentEngine{}, documentLimits())), req, 400)
	}
}

func TestDocumentHeaderSizeRejectionDoesNotReadOrRetainSlot(t *testing.T) {
	l := documentLimits()
	svc := document.NewService(&documentEngine{}, l)
	body := &observedDocumentBody{}
	req := httptest.NewRequest("POST", "/ocr/document", body)
	req.ContentLength = l.MaxRequestBytes + 1
	documentResponse(t, documentRouter(svc), req, 413)
	if body.reads.Load() != 0 {
		t.Fatal("read oversized declared upload")
	}
	job, err := svc.Acquire(context.Background())
	if err != nil {
		t.Fatalf("size rejection leaked admission: %v", err)
	}
	job.Close()
}

type documentDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
	sets     int
}

func (w *documentDeadlineRecorder) SetReadDeadline(deadline time.Time) error {
	w.deadline = deadline
	w.sets++
	return nil
}

func TestDocumentReadDeadlineReset(t *testing.T) {
	w := &documentDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	r := documentRouter(document.NewService(&documentEngine{}, documentLimits()))
	r.ServeHTTP(w, documentMultipart(t, documentPart{"file", "x.png", documentPNG(t)}))
	if w.Code != 200 || w.sets != 2 || !w.deadline.IsZero() {
		t.Fatalf("status=%d deadline=%v sets=%d", w.Code, w.deadline, w.sets)
	}
}

func TestDocumentAllErrorsReleaseAdmission(t *testing.T) {
	l := documentLimits()
	svc := document.NewService(&documentEngine{}, l)
	r := documentRouter(svc)
	for _, tc := range []struct {
		req    *http.Request
		status int
	}{
		{documentForm(nil), 400},
		{documentMultipart(t, documentPart{"file", "large.png", bytes.Repeat([]byte("x"), int(l.MaxFileBytes+1))}), 413},
		{documentMultipart(t, documentPart{"file", "x.pdf", []byte("%PDF-1.7\n")}), 415},
		{documentMultipart(t, documentPart{"file", "x.png", []byte("\x89PNG\r\n\x1a\ntruncated")}), 422},
	} {
		documentResponse(t, r, tc.req, tc.status)
		job, err := svc.Acquire(context.Background())
		if err != nil {
			t.Fatalf("status %d leaked admission: %v", tc.status, err)
		}
		job.Close()
	}
}

func TestDocumentPreviouslySpilledMultipartCleanup(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMP", tmp)
	t.Setenv("TEMP", tmp)
	t.Setenv("TMPDIR", tmp)
	req := documentMultipart(t, documentPart{"file", "x.png", documentPNG(t)})
	if err := req.ParseMultipartForm(1); err != nil {
		t.Fatal(err)
	}
	defer req.MultipartForm.RemoveAll()
	before, err := os.ReadDir(tmp)
	if err != nil || len(before) == 0 {
		t.Fatalf("test did not spill upload: %v %v", before, err)
	}
	// A middleware-parsed request cannot be re-read using MultipartReader, but
	// rejection must still remove files that the upstream parser spilled.
	documentResponse(t, documentRouter(document.NewService(&documentEngine{}, documentLimits())), req, 400)
	after, err := os.ReadDir(tmp)
	if err != nil || len(after) != 0 {
		t.Fatalf("temporary uploads leaked: %v %v", after, err)
	}
}

func TestDocumentRejectedSlowTCPUploadDoesNotDrainBody(t *testing.T) {
	l := documentLimits()
	busy := document.NewService(&documentEngine{}, l)
	job, err := busy.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	for _, tc := range []struct {
		name   string
		svc    *document.Service
		status int
	}{
		{"disabled", document.NewService(nil, l), 503}, {"busy", busy, 429},
		{"header too large", document.NewService(&documentEngine{}, l), 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(documentRouter(tc.svc))
			defer server.Close()
			conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
				t.Fatal(err)
			}
			length := int64(100)
			if tc.status == 413 {
				length = l.MaxRequestBytes + 1
			}
			_, err = fmt.Fprintf(conn, "POST /ocr/document HTTP/1.1\r\nHost: test\r\nContent-Type: application/x-www-form-urlencoded\r\nContent-Length: %d\r\n\r\nimage=", length)
			if err != nil {
				t.Fatal(err)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				t.Fatalf("rejection drained stalled body instead of responding: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, tc.status)
			}
		})
	}
}

type documentSmallWriteListener struct{ net.Listener }

type documentSmallWriteConn struct{ *net.TCPConn }

func (c *documentSmallWriteConn) Write(data []byte) (int, error) {
	// Windows can accept a single giant WSASend without waiting for the peer.
	// Small real TCP writes make backpressure observable on loopback as well.
	written := 0
	for len(data) > 0 {
		n, err := c.TCPConn.Write(data[:min(len(data), 4096)])
		written += n
		data = data[n:]
		if err != nil {
			return written, err
		}
	}
	return written, nil
}

func (l *documentSmallWriteListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if err := conn.(*net.TCPConn).SetWriteBuffer(1024); err != nil {
		conn.Close()
		return nil, err
	}
	return &documentSmallWriteConn{TCPConn: conn.(*net.TCPConn)}, nil
}

func TestDocumentSlowTCPResponseDoesNotRetainAdmission(t *testing.T) {
	returned := make(chan struct{})
	e := &documentEngine{run: func(context.Context, *image.NRGBA) ([]document.Line, error) {
		score := .9
		return []document.Line{{Text: strings.Repeat("x", 4<<20), Score: &score}}, nil
	}}
	l := documentLimits()
	l.Timeout = time.Second
	svc := document.NewService(e, l)
	r := documentRouter(svc)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.ServeHTTP(w, req)
		close(returned)
	}))
	server.Listener = &documentSmallWriteListener{Listener: server.Listener}
	server.Start()
	defer server.Close()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.(*net.TCPConn).SetReadBuffer(1024); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	request := documentForm(url.Values{"image": {base64.StdEncoding.EncodeToString(documentPNG(t))}})
	if err := request.Write(conn); err != nil {
		t.Fatal(err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), request)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 200 {
		t.Fatalf("status %d", response.StatusCode)
	}
	// Read headers only. The large JSON cannot fit in this socket's small receive
	// window, so the handler is still writing while the native engine is finished.
	select {
	case <-returned:
		t.Fatal("test did not stall the response writer")
	default:
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		job, err := svc.Acquire(context.Background())
		if err == nil {
			job.Close()
			break
		}
		if document.KindOf(err) != document.Busy {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatal("completed native work retained admission behind a stalled response")
		}
		time.Sleep(5 * time.Millisecond)
	}
	select {
	case <-returned:
		t.Fatal("response unexpectedly completed without being read")
	default:
	}
}

type documentWriteDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines           []time.Time
	deadlineDuringWrite time.Time
	deadlineDuringFlush time.Time
}

func (w *documentWriteDeadlineRecorder) SetWriteDeadline(deadline time.Time) error {
	w.deadlines = append(w.deadlines, deadline)
	return nil
}
func (w *documentWriteDeadlineRecorder) Write(data []byte) (int, error) {
	if len(w.deadlines) > 0 {
		w.deadlineDuringWrite = w.deadlines[len(w.deadlines)-1]
	}
	return w.ResponseRecorder.Write(data)
}
func (w *documentWriteDeadlineRecorder) Flush() {
	if len(w.deadlines) > 0 {
		w.deadlineDuringFlush = w.deadlines[len(w.deadlines)-1]
	}
	w.ResponseRecorder.Flush()
}

func TestDocumentResponseWriteDeadlineAndReset(t *testing.T) {
	for _, valid := range []bool{false, true} {
		t.Run(fmt.Sprint("success=", valid), func(t *testing.T) {
			w := &documentWriteDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			req := documentForm(nil)
			limit := 2 * time.Second
			if valid {
				req = documentMultipart(t, documentPart{"file", "x.png", documentPNG(t)})
				limit = 11 * time.Second
			}
			started := time.Now()
			documentRouter(document.NewService(&documentEngine{}, documentLimits())).ServeHTTP(w, req)
			if len(w.deadlines) != 2 || !w.deadlines[1].IsZero() {
				t.Fatalf("write deadline not set/reset: %v", w.deadlines)
			}
			if !w.deadlineDuringWrite.After(started) || w.deadlineDuringWrite.After(started.Add(limit)) {
				t.Fatalf("unbounded write deadline: %v", w.deadlineDuringWrite)
			}
			if w.deadlineDuringFlush != w.deadlineDuringWrite {
				t.Fatal("write deadline cleared before flushing the response")
			}
		})
	}
}

func TestDocumentTCPKeepAliveAfterJobClose(t *testing.T) {
	l := documentLimits()
	l.Timeout = 100 * time.Millisecond
	server := httptest.NewServer(documentRouter(document.NewService(&documentEngine{}, l)))
	defer server.Close()
	conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	for index := 0; index < 2; index++ {
		req := documentForm(url.Values{"image": {base64.StdEncoding.EncodeToString(documentPNG(t))}})
		if err := req.Write(conn); err != nil {
			t.Fatal(err)
		}
		resp, err := http.ReadResponse(reader, req)
		if err != nil {
			t.Fatalf("keepalive request %d: %v", index, err)
		}
		if resp.StatusCode != 200 || resp.Close {
			t.Fatalf("keepalive request %d: status=%d close=%v", index, resp.StatusCode, resp.Close)
		}
		if _, err := io.Copy(io.Discard, resp.Body); err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			time.Sleep(150 * time.Millisecond)
		}
	}
}

func TestDocumentRejectedTCPClientCanFinishUploadBeforeReadingResponse(t *testing.T) {
	imageData, err := os.ReadFile("../../../testdata/document/images/mixed.png")
	if err != nil {
		t.Fatal(err)
	}
	for _, busy := range []bool{false, true} {
		t.Run(fmt.Sprint("busy=", busy), func(t *testing.T) {
			l := documentLimits()
			l.MaxFileBytes, l.MaxRequestBytes = 1<<20, 2<<20
			var engine document.Engine
			if busy {
				engine = &documentEngine{}
			}
			svc := document.NewService(engine, l)
			if busy {
				job, err := svc.Acquire(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				defer job.Close()
			}
			entered := make(chan struct{})
			r := documentRouter(svc)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				close(entered)
				r.ServeHTTP(w, req)
			}))
			defer server.Close()
			conn, err := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			req := documentMultipart(t, documentPart{"file", "mixed.png", imageData})
			body, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			_, err = fmt.Fprintf(conn, "POST /ocr/document HTTP/1.1\r\nHost: test\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", req.Header.Get("Content-Type"), len(body))
			if err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("request did not enter handler")
			}
			// Match urllib's send-first/read-second behavior. A modest paced upload
			// must receive the HTTP rejection instead of an unread-body TCP reset.
			for len(body) > 0 {
				n, err := conn.Write(body[:min(len(body), 1024)])
				if err != nil {
					t.Fatalf("normal upload reset before HTTP error could be read: %v", err)
				}
				body = body[n:]
				time.Sleep(time.Millisecond)
			}
			resp, err := http.ReadResponse(bufio.NewReader(conn), req)
			if err != nil {
				t.Fatalf("HTTP error lost after upload: %v", err)
			}
			defer resp.Body.Close()
			var response struct {
				Code int         `json:"code"`
				Data interface{} `json:"data"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&response); err != nil {
				t.Fatal(err)
			}
			want := 503
			if busy {
				want = 429
			}
			if resp.StatusCode != want || response.Code != want || response.Data != nil {
				t.Fatalf("status=%d envelope=%+v", resp.StatusCode, response)
			}
			if busy && resp.Header.Get("Retry-After") != "1" {
				t.Fatal("missing Retry-After")
			}
		})
	}
}
