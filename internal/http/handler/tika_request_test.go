package handler

import (
	"bytes"
	"net/http/httptest"
	"testing"

	"ocr_api/internal/document"
)

func TestTikaDispositionMetadata(t *testing.T) {
	for _, tc := range []struct{ header, name string }{
		{"", ""},
		{`attachment; filename="fallback.png"`, "fallback.png"},
		{"attachment; filename=fallback.png; filename*=UTF-8''%E4%B8%AD%E6%96%87.png", "\u4e2d\u6587.png"},
		{`attachment; filename="../../input.png"`, "../../input.png"},
	} {
		r := httptest.NewRequest("PUT", "/tika", bytes.NewReader([]byte("raw bytes")))
		r.Header.Set("Content-Disposition", tc.header)
		parsed, err := readTikaRequest(r, document.DefaultLimits())
		if err != nil || parsed.FileName != tc.name || string(parsed.Data) != "raw bytes" || parsed.OCRMode != "auto" {
			t.Fatalf("metadata=%+v err=%v; filename want %q", parsed, err, tc.name)
		}
	}
}
