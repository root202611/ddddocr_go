package router

import (
	"github.com/gin-gonic/gin"

	"ocr_api/internal/http/handler"
)

func New(h *handler.OCRHandler) *gin.Engine {
	r := gin.Default()
	r.MaxMultipartMemory = 8 << 20
	r.POST("/ocr", h.OCR)
	r.POST("/slide_match", h.SlideMatch)
	r.GET("/health", handler.Health)
	return r
}
