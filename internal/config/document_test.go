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
