package config

import (
	"fmt"
	"ocr_api/internal/document"
	"os"
	"strconv"
	"time"
)

type DocumentConfig struct {
	Enabled        bool
	DetModelPath   string
	RecModelPath   string
	KeysPath       string
	PDFBackendPath string
	PDFOptions     document.PDFOptions
	Limits         document.Limits
	Error          error
}

type Config struct {
	Addr        string
	ModelPath   string
	CharsetPath string
	ORTLib      string
	Document    DocumentConfig
}

func Load() Config {
	addr := os.Getenv("OCR_ADDR")
	if addr == "" {
		addr = ":8000"
	}

	modelPath := os.Getenv("OCR_MODEL_PATH")
	if modelPath == "" {
		modelPath = "common_old.onnx"
	}
	charsetPath := os.Getenv("OCR_CHARSET_PATH")
	if charsetPath == "" {
		charsetPath = "common_old.charset.json"
	}

	ortLib := os.Getenv("ORT_LIB_PATH")
	if ortLib == "" {
		// Keep compatibility with upstream onnxruntime_go env naming.
		ortLib = os.Getenv("ONNXRUNTIME_SHARED_LIBRARY_PATH")
	}

	return Config{
		Addr:        addr,
		ModelPath:   modelPath,
		CharsetPath: charsetPath,
		ORTLib:      ortLib,
		Document:    loadDocument(),
	}
}

func loadDocument() DocumentConfig {
	d := DocumentConfig{Limits: document.DefaultLimits(), PDFOptions: document.DefaultPDFOptions(), PDFBackendPath: os.Getenv("OCR_PDF_BACKEND_PATH"), DetModelPath: os.Getenv("OCR_DET_MODEL_PATH"), RecModelPath: os.Getenv("OCR_REC_MODEL_PATH"), KeysPath: os.Getenv("OCR_KEYS_PATH")}
	if raw := os.Getenv("OCR_DOCUMENT_ENABLED"); raw != "" {
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			d.Error = fmt.Errorf("invalid OCR_DOCUMENT_ENABLED")
			return d
		}
		d.Enabled = enabled
	}
	if !d.Enabled {
		return d
	}
	if d.DetModelPath == "" || d.RecModelPath == "" || d.KeysPath == "" || d.PDFBackendPath == "" {
		d.Error = fmt.Errorf("document detector, recognizer, dictionary and PDF backend paths are required")
		return d
	}
	readLimit := func(name string, fallback, maxValue int64) int64 {
		raw := os.Getenv(name)
		if raw == "" {
			return fallback
		}
		value, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || value <= 0 || value > maxValue {
			d.Error = fmt.Errorf("invalid %s (must be 1..%d)", name, maxValue)
			return fallback
		}
		return value
	}
	d.Limits.MaxFileBytes = readLimit("OCR_MAX_FILE_BYTES", d.Limits.MaxFileBytes, 32<<20)
	d.Limits.MaxRequestBytes = readLimit("OCR_MAX_REQUEST_BYTES", d.Limits.MaxRequestBytes, 48<<20)
	d.Limits.MaxImagePixels = readLimit("OCR_MAX_IMAGE_PIXELS", d.Limits.MaxImagePixels, 25000000)
	d.Limits.MaxPages = int(readLimit("OCR_MAX_PAGES", int64(d.Limits.MaxPages), 20))
	d.Limits.Concurrency = int(readLimit("OCR_DOCUMENT_CONCURRENCY", int64(d.Limits.Concurrency), 4))
	d.Limits.Timeout = time.Duration(readLimit("OCR_DOCUMENT_TIMEOUT_SECONDS", int64(d.Limits.Timeout/time.Second), 240)) * time.Second
	d.PDFOptions.DPI = int(readLimit("OCR_PDF_DPI", 200, 300))
	if d.PDFOptions.DPI < 100 {
		d.Error = fmt.Errorf("invalid OCR_PDF_DPI (must be 100..300)")
	}
	d.PDFOptions.MaxTempBytes = readLimit("OCR_MAX_TEMP_BYTES", 256<<20, 256<<20)
	if mode := os.Getenv("OCR_PDF_MODE"); mode != "" {
		if mode != "auto" && mode != "force" {
			d.Error = fmt.Errorf("invalid OCR_PDF_MODE")
		} else {
			d.PDFOptions.Mode = mode
		}
	}
	if d.Limits.MaxRequestBytes < d.Limits.MaxFileBytes {
		d.Error = fmt.Errorf("OCR_MAX_REQUEST_BYTES must cover OCR_MAX_FILE_BYTES")
	}
	return d
}
