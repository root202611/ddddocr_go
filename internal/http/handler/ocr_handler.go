package handler

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"ocr_api/internal/model"
	"ocr_api/internal/service"
)

type OCRHandler struct {
	svc service.OCRService
}

var (
	errMissingImage       = errors.New("missing image")
	errInvalidBase64      = errors.New("invalid base64")
	errInvalidUploadImage = errors.New("invalid uploaded file")
)

func NewOCRHandler(svc service.OCRService) *OCRHandler {
	return &OCRHandler{svc: svc}
}

func (h *OCRHandler) OCR(c *gin.Context) {
	fileHeader, fileErr := c.FormFile("file")
	if fileErr != nil && !errors.Is(fileErr, http.ErrMissingFile) {
		writeResp(c, http.StatusBadRequest, fmt.Sprintf("Invalid multipart form: %v", fileErr), nil)
		return
	}
	imageStr := c.PostForm("image")
	probability := strings.EqualFold(c.DefaultPostForm("probability", "false"), "true")
	charsets := c.PostForm("charsets")
	pngFix := strings.EqualFold(c.DefaultPostForm("png_fix", "false"), "true")

	imageBytes, err := decodeImage(c, fileHeader, imageStr)
	if err != nil {
		if errors.Is(err, errMissingImage) {
			writeResp(c, http.StatusBadRequest, "Either file or image must be provided", nil)
			return
		}
		if errors.Is(err, errInvalidBase64) {
			writeResp(c, http.StatusBadRequest, "Invalid base64 string", nil)
			return
		}
		if errors.Is(err, errInvalidUploadImage) {
			writeResp(c, http.StatusBadRequest, "Invalid uploaded file; please upload a real file, not a directory", nil)
			return
		}
		writeResp(c, http.StatusBadRequest, err.Error(), nil)
		return
	}

	text, _, err := h.svc.Recognize(c.Request.Context(), imageBytes, probability, charsets, pngFix)
	if err != nil {
		writeResp(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}

	// Align with legacy Python API: data is plain classification string.
	writeResp(c, http.StatusOK, "Success", text)
}

func (h *OCRHandler) SlideMatch(c *gin.Context) {
	targetFile, targetErr := c.FormFile("target_file")
	if targetErr != nil && !errors.Is(targetErr, http.ErrMissingFile) {
		writeResp(c, http.StatusBadRequest, fmt.Sprintf("Invalid multipart form: %v", targetErr), nil)
		return
	}
	backgroundFile, backgroundErr := c.FormFile("background_file")
	if backgroundErr != nil && !errors.Is(backgroundErr, http.ErrMissingFile) {
		writeResp(c, http.StatusBadRequest, fmt.Sprintf("Invalid multipart form: %v", backgroundErr), nil)
		return
	}
	target := c.PostForm("target")
	background := c.PostForm("background")
	simpleTarget := strings.EqualFold(c.DefaultPostForm("simple_target", "false"), "true")

	if (targetFile == nil && strings.TrimSpace(target) == "") || (backgroundFile == nil && strings.TrimSpace(background) == "") {
		writeResp(c, http.StatusBadRequest, "Both target and background must be provided", nil)
		return
	}

	if targetFile != nil && backgroundFile != nil && (targetFile.Size == 0 || backgroundFile.Size == 0) {
		writeResp(c, http.StatusBadRequest, "Both target and background must be provided", nil)
		return
	}

	targetBytes, err := decodeImage(c, targetFile, target)
	if err != nil {
		if errors.Is(err, errInvalidBase64) {
			writeResp(c, http.StatusBadRequest, "Invalid base64 string", nil)
			return
		}
		if errors.Is(err, errInvalidUploadImage) {
			writeResp(c, http.StatusBadRequest, "Invalid uploaded file; please upload a real file, not a directory", nil)
			return
		}
		writeResp(c, http.StatusBadRequest, "Both target and background must be provided", nil)
		return
	}
	backgroundBytes, err := decodeImage(c, backgroundFile, background)
	if err != nil {
		if errors.Is(err, errInvalidBase64) {
			writeResp(c, http.StatusBadRequest, "Invalid base64 string", nil)
			return
		}
		if errors.Is(err, errInvalidUploadImage) {
			writeResp(c, http.StatusBadRequest, "Invalid uploaded file; please upload a real file, not a directory", nil)
			return
		}
		writeResp(c, http.StatusBadRequest, "Both target and background must be provided", nil)
		return
	}

	result, err := h.svc.SlideMatch(c.Request.Context(), targetBytes, backgroundBytes, simpleTarget)
	if err != nil {
		writeResp(c, http.StatusInternalServerError, err.Error(), nil)
		return
	}
	writeResp(c, http.StatusOK, "Success", result)
}

func Health(c *gin.Context) {
	writeResp(c, http.StatusOK, "Service is healthy", nil)
}

func writeResp(c *gin.Context, code int, msg string, data interface{}) {
	c.JSON(code, model.APIResponse{Code: code, Message: msg, Data: data})
}

func decodeImage(_ *gin.Context, fileHeader *multipart.FileHeader, imageStr string) ([]byte, error) {
	if fileHeader == nil && strings.TrimSpace(imageStr) == "" {
		return nil, errMissingImage
	}
	if fileHeader != nil {
		f, err := fileHeader.Open()
		if err != nil {
			if strings.TrimSpace(imageStr) == "" {
				return nil, errInvalidUploadImage
			}
			// Fall back to image field when file upload is invalid.
			goto parseImageField
		}
		defer f.Close()
		data, err := io.ReadAll(f)
		if err != nil {
			if strings.TrimSpace(imageStr) == "" {
				return nil, errInvalidUploadImage
			}
			// Fall back to image field when file upload is unreadable.
			goto parseImageField
		}
		if len(data) > 0 {
			return data, nil
		}
	}

parseImageField:
	val := strings.TrimSpace(imageStr)
	if strings.HasPrefix(val, "data:image/") || strings.HasPrefix(val, "data:application/") {
		parts := strings.SplitN(val, ",", 2)
		if len(parts) != 2 {
			return nil, errInvalidBase64
		}
		val = parts[1]
	}
	decoded, err := base64.StdEncoding.DecodeString(val)
	if err != nil {
		return nil, errInvalidBase64
	}
	return decoded, nil
}
