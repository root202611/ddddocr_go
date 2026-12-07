package main

import (
	"log"

	"ocr_api/internal/config"
	"ocr_api/internal/http/handler"
	"ocr_api/internal/http/router"
	"ocr_api/internal/onnx"
)

func main() {
	cfg := config.Load()
	if cfg.ORTLib != "" {
		log.Printf("using onnxruntime dll: %s", cfg.ORTLib)
	}

	recognizer, err := onnx.NewRecognizer(cfg.ModelPath, cfg.CharsetPath, cfg.ORTLib)
	if err != nil {
		log.Fatalf("init recognizer failed: %v", err)
	}
	defer func() {
		if err := recognizer.Close(); err != nil {
			log.Printf("close recognizer: %v", err)
		}
	}()

	h := handler.NewOCRHandler(recognizer)
	r := router.New(h)

	log.Printf("ocr api listening on %s", cfg.Addr)
	if err := r.Run(cfg.Addr); err != nil {
		log.Fatalf("run server failed: %v", err)
	}
}
