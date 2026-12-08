package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"ocr_api/internal/config"
	"ocr_api/internal/document"
	"ocr_api/internal/http/handler"
	"ocr_api/internal/http/router"
	"ocr_api/internal/onnx"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg := config.Load()
	if cfg.ORTLib != "" {
		log.Printf("using onnxruntime dll: %s", cfg.ORTLib)
	}

	runtime, err := onnx.NewRuntime(cfg.ORTLib)
	if err != nil {
		return fmt.Errorf("init runtime failed: %w", err)
	}
	defer func() {
		if err := runtime.Close(); err != nil {
			log.Printf("close runtime: %v", err)
		}
	}()
	recognizer, err := onnx.NewRecognizerWithRuntime(runtime, cfg.ModelPath, cfg.CharsetPath)
	if err != nil {
		return fmt.Errorf("init recognizer failed: %w", err)
	}
	defer func() {
		if err := recognizer.Close(); err != nil {
			log.Printf("close recognizer: %v", err)
		}
	}()
	var engine document.Engine
	var pdfBackend document.PDFBackend
	if cfg.Document.Enabled {
		if cfg.Document.Error != nil {
			log.Printf("document OCR unavailable: %v", cfg.Document.Error)
		} else {
			backend, backendErr := document.NewPopplerBackend(cfg.Document.PDFBackendPath)
			var candidate *onnx.DocumentRecognizer
			initErr := backendErr
			if initErr == nil {
				candidate, initErr = onnx.NewDocumentRecognizer(runtime, cfg.Document.DetModelPath, cfg.Document.RecModelPath, cfg.Document.KeysPath, cfg.Document.Limits.MaxImagePixels)
			}
			if initErr != nil {
				log.Printf("document OCR unavailable: PDF backend %q; cause=%q", cfg.Document.PDFBackendPath, diagnosticError(initErr))
			} else {
				engine = candidate
				pdfBackend = backend
				log.Printf("document OCR ready: PP-OCRv5 mobile, PNG/JPEG and native/scanned/mixed PDF")
			}
		}
	}
	documents := document.NewServiceWithPDF(engine, cfg.Document.Limits, pdfBackend, cfg.Document.PDFOptions)
	defer func() {
		if err := documents.Close(); err != nil {
			log.Printf("close document OCR: %v", err)
		}
	}()

	h := handler.NewOCRHandler(recognizer)
	r := router.New(h, handler.NewDocumentHandler(documents))

	log.Printf("ocr api listening on %s", cfg.Addr)
	server := &http.Server{Addr: cfg.Addr, Handler: r}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stopped := make(chan error, 1)
	go func() { stopped <- server.ListenAndServe() }()
	select {
	case err := <-stopped:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("run server failed: %w", err)
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return fmt.Errorf("shutdown server: %w", err)
		}
		if err := <-stopped; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	}
	return nil
}

func diagnosticError(err error) string {
	var parts []string
	for e := err; e != nil; e = errors.Unwrap(e) {
		if message := e.Error(); message != "" {
			parts = append(parts, message)
		}
	}
	return strings.Join(parts, ": ")
}
