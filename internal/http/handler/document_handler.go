package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"ocr_api/internal/document"
	"ocr_api/internal/model"
)

type DocumentHandler struct{ svc *document.Service }

func NewDocumentHandler(svc *document.Service) *DocumentHandler { return &DocumentHandler{svc: svc} }

func (h *DocumentHandler) Document(c *gin.Context) {
	h.handleDocument(c, readDocumentRequest, writeDocumentError, func(result document.Result) {
		writeDocumentResponse(c, http.StatusOK, "Success", result, 10*time.Second)
	})
}

func (h *DocumentHandler) handleDocument(c *gin.Context, read func(*http.Request, document.Limits) (document.Request, error), writeError func(*gin.Context, error), writeResult func(document.Result)) {
	task := startDocumentTask(c)
	var job *document.Job
	defer func() {
		if recovered := recover(); recovered != nil {
			// Panic values can contain input or recognized text. Do not forward
			// them to Gin's default recovery logger or the public response.
			task.Kind = string(document.Internal)
			if !c.Writer.Written() {
				writeError(c, document.Fail(document.Internal, "document handler panic", nil))
			}
		}
		if job != nil {
			if format, pages := job.Metadata(); format != "" {
				task.Format, task.Pages = format, pages
			}
		}
		task.finish(c)
	}()
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if h.svc == nil {
		writeError(c, document.Fail(document.Unavailable, "", nil))
		return
	}
	// Admission starts the total budget, before even the first upload byte is read.
	var err error
	job, err = h.svc.Acquire(c.Request.Context())
	if err != nil {
		writeError(c, err)
		return
	}
	defer job.Close()
	limits := h.svc.Limits()
	if c.Request.ContentLength > limits.MaxRequestBytes {
		writeError(c, document.Fail(document.TooLarge, "", nil))
		return
	}
	ctx := job.Context()
	body := http.MaxBytesReader(c.Writer, c.Request.Body, limits.MaxRequestBytes)
	c.Request.Body = body
	controller := http.NewResponseController(c.Writer)
	deadlineSet := false
	if deadline, ok := ctx.Deadline(); ok {
		deadlineSet = controller.SetReadDeadline(deadline) == nil
	}
	// Gin unwraps to net/http's writer. A socket deadline interrupts real uploads;
	// closing the body also wakes cooperative readers when the request is canceled.
	callbackDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(callbackDone)
		if deadlineSet {
			_ = controller.SetReadDeadline(time.Now())
		}
		_ = body.Close()
	})
	var cleanupOnce sync.Once
	cleanupUpload := func() {
		cleanupOnce.Do(func() {
			if !stop() {
				<-callbackDone
			}
			_ = body.Close()
			if deadlineSet {
				_ = controller.SetReadDeadline(time.Time{})
			}
		})
	}
	defer cleanupUpload()
	if err := ctx.Err(); err != nil {
		writeError(c, err)
		return
	}
	request, err := read(c.Request, limits)
	if err != nil {
		writeError(c, documentRequestError(ctx, err))
		return
	}
	// Do not detach native work: the job retains its slot until Parse returns.
	result, err := job.Parse(request)
	if err != nil {
		writeError(c, documentRequestError(ctx, err))
		return
	}
	// Stop the upload callback before Close cancels its context; otherwise it
	// could install an expired read deadline on this connection's next request.
	cleanupUpload()
	job.Close()
	// Native admission does not cover response transfer to a slow reader.
	writeResult(result)
}

func documentRequestError(ctx context.Context, err error) error {
	// A socket read deadline may cancel net/http's parent context before the
	// Go context timer runs. An elapsed service budget is still a 504, not 408.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var timed net.Error
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return document.Fail(document.TooLarge, "", err)
	}
	if errors.As(err, &timed) && timed.Timeout() {
		return context.DeadlineExceeded
	}
	return err
}

func writeDocumentResponse(c *gin.Context, code int, message string, data interface{}, budget time.Duration) {
	payload, err := json.Marshal(model.APIResponse{Code: code, Message: message, Data: data})
	if err != nil {
		writeDocumentError(c, err)
		return
	}
	writeDocumentData(c, code, "application/json; charset=utf-8", payload, budget)
}

func writeDocumentData(c *gin.Context, code int, contentType string, payload []byte, budget time.Duration) {
	controller := http.NewResponseController(c.Writer)
	if controller.SetWriteDeadline(time.Now().Add(budget)) == nil {
		defer controller.SetWriteDeadline(time.Time{})
	}
	c.Header("Content-Length", strconv.Itoa(len(payload)))
	c.Data(code, contentType, payload)
	// Small bodies may remain in net/http's buffer. Flush while the deadline is
	// still active rather than leaving an unbounded write after handler return.
	_ = controller.Flush()
}

func readDocumentRequest(r *http.Request, limits document.Limits) (document.Request, error) {
	request := document.Request{MaxPages: limits.MaxPages, OCRMode: "auto"}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return request, document.Fail(document.InvalidInput, "", err)
	}
	fields := make(map[string]string)
	seen := make(map[string]bool)
	switch mediaType {
	case "multipart/form-data":
		reader, err := r.MultipartReader()
		if err != nil {
			return request, document.Fail(document.InvalidInput, "", err)
		}
		for {
			part, err := reader.NextPart()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return request, document.Fail(document.InvalidInput, "", err)
			}
			name := part.FormName()
			if name == "file" || name == "image" || name == "max_pages" || name == "ocr_mode" || name == "return_boxes" {
				if seen[name] {
					return request, document.Fail(document.InvalidInput, "", nil)
				}
				seen[name] = true
			}
			if seen["file"] && seen["image"] {
				return request, document.Fail(document.InvalidInput, "", nil)
			}
			switch name {
			case "file":
				if part.FileName() == "" {
					return request, document.Fail(document.InvalidInput, "", nil)
				}
				request.FileName = part.FileName()
				request.Data, err = readDocumentBounded(part, limits.MaxFileBytes)
			case "image":
				if part.FileName() != "" {
					return request, document.Fail(document.InvalidInput, "", nil)
				}
				// Encoded input is separately bounded by the entire raw-request limit.
				var encoded []byte
				encoded, err = readDocumentBounded(part, limits.MaxRequestBytes)
				if err == nil {
					request.Data, err = decodeDocumentBase64(string(encoded), limits.MaxFileBytes)
				}
			case "max_pages", "ocr_mode", "return_boxes":
				var data []byte
				data, err = readDocumentBounded(part, 128)
				if err == nil {
					fields[name] = string(data)
				}
			default:
				_, err = io.Copy(io.Discard, part)
				if err != nil {
					err = document.Fail(document.InvalidInput, "", err)
				}
			}
			if err != nil {
				return request, document.Fail(document.KindOf(err), "", err)
			}
			if err := part.Close(); err != nil {
				return request, document.Fail(document.InvalidInput, "", err)
			}
		}
		// Include MIME epilogues in the raw-body limit, not just recognized parts.
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			return request, document.Fail(document.InvalidInput, "", err)
		}
	case "application/x-www-form-urlencoded":
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return request, document.Fail(document.InvalidInput, "", err)
		}
		values, err := url.ParseQuery(string(data))
		if err != nil {
			return request, document.Fail(document.InvalidInput, "", err)
		}
		for name, value := range values {
			if name != "file" && name != "image" && name != "max_pages" && name != "ocr_mode" && name != "return_boxes" {
				continue
			}
			if len(value) != 1 || name == "file" {
				return request, document.Fail(document.InvalidInput, "", nil)
			}
			seen[name], fields[name] = true, value[0]
		}
		if seen["image"] {
			request.Data, err = decodeDocumentBase64(fields["image"], limits.MaxFileBytes)
			if err != nil {
				return request, err
			}
		}
	default:
		return request, document.Fail(document.InvalidInput, "", nil)
	}
	if seen["file"] == seen["image"] || len(request.Data) == 0 {
		return request, document.Fail(document.InvalidInput, "", nil)
	}
	request.ImageOnly = seen["image"]
	if value, ok := fields["max_pages"]; ok {
		pages, err := strconv.Atoi(value)
		if err != nil || pages <= 0 || pages > limits.MaxPages {
			return request, document.Fail(document.InvalidInput, "", nil)
		}
		request.MaxPages = pages
	}
	if value, ok := fields["ocr_mode"]; ok {
		if value != "auto" && value != "force" {
			return request, document.Fail(document.InvalidInput, "", nil)
		}
		request.OCRMode = value
	}
	if value, ok := fields["return_boxes"]; ok {
		if value != "true" && value != "false" {
			return request, document.Fail(document.InvalidInput, "", nil)
		}
		request.ReturnBoxes = value == "true"
	}
	return request, nil
}

func readDocumentBounded(reader io.Reader, limit int64) ([]byte, error) {
	// Grow only as bytes arrive; never preallocate from untrusted upload metadata
	// or the length of a Base64 string that has not yet been decoded.
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if int64(len(data)) > limit {
		return nil, document.Fail(document.TooLarge, "", nil)
	}
	if err != nil {
		return nil, document.Fail(document.InvalidInput, "", err)
	}
	return data, nil
}

func decodeDocumentBase64(value string, limit int64) ([]byte, error) {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "data:") {
		header, payload, ok := strings.Cut(value, ",")
		if !ok || !strings.HasSuffix(header, ";base64") {
			return nil, document.Fail(document.InvalidInput, "", nil)
		}
		value = payload
	}
	data, err := readDocumentBounded(base64.NewDecoder(base64.StdEncoding, strings.NewReader(value)), limit)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, document.Fail(document.InvalidInput, "", nil)
	}
	return data, nil
}

func writeDocumentError(c *gin.Context, err error) {
	writeDocumentFailure(c, err, true)
}

func writeDocumentFailure(c *gin.Context, err error, jsonResponse bool) {
	recordDocumentFailure(c, err)
	// Send the rejection before draining, without net/http's implicit pre-write
	// drain. Do not close an unread body yet: Windows can reset an uploading peer
	// before a send-first/read-second client has received the HTTP response.
	c.Header("Connection", "close")
	controller := http.NewResponseController(c.Writer)
	_ = controller.EnableFullDuplex()
	status, message := documentErrorStatus(err)
	if status == http.StatusTooManyRequests {
		c.Header("Retry-After", "1")
	}
	if jsonResponse {
		writeDocumentResponse(c, status, message, nil, time.Second)
	} else {
		writeDocumentData(c, status, "text/plain; charset=utf-8", []byte(message), time.Second)
	}
	if c.Request.Body != nil {
		if controller.SetReadDeadline(time.Now().Add(time.Second)) == nil {
			defer controller.SetReadDeadline(time.Time{})
			_, _ = io.Copy(io.Discard, io.LimitReader(c.Request.Body, document.DefaultLimits().MaxRequestBytes))
			// Close may itself try to drain after the byte cap is reached.
			_ = controller.SetReadDeadline(time.Now())
		}
		_ = c.Request.Body.Close()
	}
}

func documentErrorStatus(err error) (int, string) {
	status, message := http.StatusInternalServerError, "Document OCR failed"
	switch document.KindOf(err) {
	case document.InvalidInput:
		status, message = http.StatusBadRequest, "Invalid document request"
	case document.TooLarge:
		status, message = http.StatusRequestEntityTooLarge, "Document request exceeds size limits"
	case document.Unsupported:
		status, message = http.StatusUnsupportedMediaType, "Unsupported document format"
	case document.Unprocessable:
		status, message = http.StatusUnprocessableEntity, "Document could not be processed"
	case document.Busy:
		status, message = http.StatusTooManyRequests, "Document OCR is busy"
	case document.Unavailable:
		status, message = http.StatusServiceUnavailable, "Document OCR is unavailable"
	case document.Timeout:
		status, message = http.StatusGatewayTimeout, "Document OCR timed out"
	case document.Canceled:
		// 408 is an HTTP-level cancellation outcome, unlike nonstandard 499.
		status, message = http.StatusRequestTimeout, "Document request canceled"
	}
	return status, message
}
