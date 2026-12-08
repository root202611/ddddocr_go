package handler

import (
	"mime"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"ocr_api/internal/document"
)

// This identifier advertises the DeepTutor protocol subset, not Apache Tika.
const tikaProtocolVersion = "4.0.0-ocr-api"

func (h *DocumentHandler) Version(c *gin.Context) {
	if h.svc == nil || !h.svc.Ready() {
		writeTikaError(c, document.Fail(document.Unavailable, "", nil))
		return
	}
	writeDocumentData(c, http.StatusOK, "text/plain; charset=utf-8", []byte(tikaProtocolVersion), time.Second)
}

func (h *DocumentHandler) Tika(c *gin.Context) {
	h.handleDocument(c, readTikaRequest, writeTikaError, func(result document.Result) {
		writeDocumentData(c, http.StatusOK, "text/markdown; charset=utf-8", []byte(result.Markdown), 10*time.Second)
	})
}

func readTikaRequest(r *http.Request, limits document.Limits) (document.Request, error) {
	request := document.Request{MaxPages: limits.MaxPages, OCRMode: "auto"}
	if disposition := r.Header.Get("Content-Disposition"); disposition != "" {
		_, params, err := mime.ParseMediaType(disposition)
		if err != nil {
			return request, document.Fail(document.InvalidInput, "", err)
		}
		// ParseMediaType handles RFC 5987 filename*. The name is metadata only;
		// format detection uses bytes, and no filesystem path is derived from it.
		request.FileName = params["filename"]
	}
	data, err := readDocumentBounded(r.Body, limits.MaxFileBytes)
	if err != nil {
		return request, err
	}
	if len(data) == 0 {
		return request, document.Fail(document.InvalidInput, "", nil)
	}
	request.Data = data
	return request, nil
}

func writeTikaError(c *gin.Context, err error) { writeDocumentFailure(c, err, false) }
