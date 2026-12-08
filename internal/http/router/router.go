package router

import (
	"github.com/gin-gonic/gin"

	"ocr_api/internal/http/handler"
)

func New(h *handler.OCRHandler, documents ...*handler.DocumentHandler) *gin.Engine {
	r := gin.New()
	// Upload handlers emit content-free task records and recover without dumping
	// request headers or panic values. Never log query payloads on other paths.
	r.Use(gin.LoggerWithConfig(gin.LoggerConfig{
		SkipPaths:       []string{"/ocr/document", "/tika", "/version"},
		SkipQueryString: true,
	}), gin.Recovery())
	r.MaxMultipartMemory = 8 << 20
	r.POST("/ocr", h.OCR)
	r.POST("/slide_match", h.SlideMatch)
	r.GET("/health", handler.Health)
	documentHandler := handler.NewDocumentHandler(nil)
	if len(documents) > 0 && documents[0] != nil {
		documentHandler = documents[0]
	}
	r.POST("/ocr/document", documentHandler.Document)
	r.GET("/version", documentHandler.Version)
	r.PUT("/tika", documentHandler.Tika)
	return r
}
