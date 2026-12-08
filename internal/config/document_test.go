package config

import (
	"testing"
	"time"
)

func TestDocumentDisabledByDefault(t *testing.T) {
	t.Setenv("OCR_DOCUMENT_ENABLED", "")
	cfg := Load()
	if cfg.Document.Enabled {
		t.Fatal("document enabled by default")
	}
	if cfg.Document.Limits.Timeout != 240*time.Second || cfg.Document.Limits.MaxFileBytes != 32<<20 {
		t.Fatalf("bad defaults: %+v", cfg.Document)
	}
}
func TestDocumentConfigRequiresPathsAndValidLimits(t *testing.T) {
	t.Setenv("OCR_DOCUMENT_ENABLED", "true")
	t.Setenv("OCR_DET_MODEL_PATH", "")
	t.Setenv("OCR_REC_MODEL_PATH", "")
	t.Setenv("OCR_KEYS_PATH", "")
	if Load().Document.Error == nil {
		t.Fatal("missing model paths accepted")
	}
	t.Setenv("OCR_DET_MODEL_PATH", "det.onnx")
	t.Setenv("OCR_REC_MODEL_PATH", "rec.onnx")
	t.Setenv("OCR_KEYS_PATH", "keys.txt")
	t.Setenv("OCR_PDF_BACKEND_PATH", "poppler")
	cfg := Load()
	if !cfg.Document.Enabled || cfg.Document.Error != nil {
		t.Fatalf("valid config: %+v", cfg.Document)
	}
	for _, invalid := range []string{"0", "-1", "abc", "33554433"} {
		t.Setenv("OCR_MAX_FILE_BYTES", invalid)
		if Load().Document.Error == nil {
			t.Fatalf("bad limit accepted: %s", invalid)
		}
	}
}

func TestPDFConfig(t *testing.T) {
	t.Setenv("OCR_DOCUMENT_ENABLED", "true")
	t.Setenv("OCR_DET_MODEL_PATH", "det.onnx")
	t.Setenv("OCR_REC_MODEL_PATH", "rec.onnx")
	t.Setenv("OCR_KEYS_PATH", "keys.txt")
	t.Setenv("OCR_PDF_BACKEND_PATH", "")
	if Load().Document.Error == nil {
		t.Fatal("missing PDF path accepted")
	}
	t.Setenv("OCR_PDF_BACKEND_PATH", "poppler")
	t.Setenv("OCR_PDF_DPI", "")
	t.Setenv("OCR_PDF_MODE", "")
	t.Setenv("OCR_MAX_TEMP_BYTES", "")
	cfg := Load().Document
	if cfg.Error != nil || cfg.PDFOptions.DPI != 200 || cfg.PDFOptions.Mode != "auto" || cfg.PDFOptions.MaxTempBytes != 256<<20 {
		t.Fatalf("PDF defaults %+v", cfg)
	}
	for _, tc := range []struct{ key, value string }{{"OCR_PDF_DPI", "99"}, {"OCR_PDF_DPI", "301"}, {"OCR_PDF_DPI", "x"}, {"OCR_PDF_MODE", "other"}, {"OCR_MAX_TEMP_BYTES", "0"}, {"OCR_MAX_TEMP_BYTES", "268435457"}} {
		t.Run(tc.key+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)
			if Load().Document.Error == nil {
				t.Fatal("invalid PDF option accepted")
			}
		})
	}
	t.Setenv("OCR_PDF_DPI", "100")
	t.Setenv("OCR_PDF_MODE", "force")
	t.Setenv("OCR_MAX_TEMP_BYTES", "4096")
	if cfg := Load().Document; cfg.Error != nil || cfg.PDFOptions.DPI != 100 || cfg.PDFOptions.Mode != "force" || cfg.PDFOptions.MaxTempBytes != 4096 {
		t.Fatalf("valid tightened options %+v", cfg)
	}
}
