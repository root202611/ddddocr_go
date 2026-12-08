package handler_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"ocr_api/internal/document"
)

type handlerPDFBackend struct {
	raster bool
	err    error
}

func (b *handlerPDFBackend) Inspect(context.Context, string, int) (document.PDFInfo, error) {
	return document.PDFInfo{Pages: []document.PDFPageInfo{{Page: 1, WidthPoints: 640, HeightPoints: 180}, {Page: 2, WidthPoints: 640, HeightPoints: 180, HasRaster: b.raster}}}, b.err
}
func (*handlerPDFBackend) ExtractText(_ context.Context, _ string, page int) (string, error) {
	if page == 1 {
		return "Native Chinese 中文\n\nKeep  two spaces\n", nil
	}
	return "Second page\n", nil
}
func (*handlerPDFBackend) RenderPage(context.Context, string, int, int, string, int64) error {
	panic("unexpected render")
}

func TestNativePDFHTTPContracts(t *testing.T) {
	data := []byte("%PDF-1.7\nexample")
	r := tikaRouter(document.NewServiceWithPDF(&documentEngine{}, document.DefaultLimits(), &handlerPDFBackend{}, document.DefaultPDFOptions()))
	for _, boxes := range []bool{true, false} {
		req := documentMultipart(t, documentPart{"file", "原生.pdf", data}, documentPart{"return_boxes", "", []byte(map[bool]string{true: "true", false: "false"}[boxes])})
		envelope := documentResponse(t, r, req, 200)
		var result struct {
			Markdown  string
			PageCount int `json:"page_count"`
			Pages     []struct {
				Method string
				Lines  []map[string]json.RawMessage
			}
		}
		if err := json.Unmarshal(envelope["data"], &result); err != nil {
			t.Fatal(err)
		}
		if result.PageCount != 2 || result.Pages[0].Method != "text_layer" || !strings.Contains(result.Markdown, "Keep  two spaces") {
			t.Fatalf("native result %s", envelope["data"])
		}
		for _, page := range result.Pages {
			for _, line := range page.Lines {
				if string(line["score"]) != "null" {
					t.Fatalf("fake confidence %s", line["score"])
				}
				box, exists := line["box"]
				if exists != boxes || (boxes && string(box) != "null") {
					t.Fatalf("box contract %v", line)
				}
			}
		}
		markdown := tikaResponse(t, r, tikaRequest(data, "attachment; filename*=UTF-8''%E5%8E%9F%E7%94%9F.pdf"), 200, "text/markdown; charset=utf-8")
		if markdown != result.Markdown {
			t.Fatal("JSON/Tika PDF Markdown drift")
		}
	}
	encoded := base64.StdEncoding.EncodeToString(data)
	documentResponse(t, r, documentForm(url.Values{"image": {encoded}}), 415)
	documentResponse(t, r, documentMultipart(t, documentPart{"image", "", []byte(encoded)}), 415)
	documentResponse(t, r, documentMultipart(t, documentPart{"file", "native.pdf", data}, documentPart{"max_pages", "", []byte("1")}), 413)
}

func TestNativePDFHTTPNoPartialResponse(t *testing.T) {
	for _, unavailable := range []bool{true, false} {
		backend := &handlerPDFBackend{raster: !unavailable}
		status := 422
		if unavailable {
			backend.err = document.Fail(document.Unavailable, "C:/secret/pdfinfo.exe", nil)
			status = 503
		}
		r := tikaRouter(document.NewServiceWithPDF(&documentEngine{}, document.DefaultLimits(), backend, document.DefaultPDFOptions()))
		documentResponse(t, r, documentMultipart(t, documentPart{"file", "input.pdf", []byte("%PDF-1.7")}), status)
		tikaResponse(t, r, tikaRequest([]byte("%PDF-1.7"), ""), status, "text/plain; charset=utf-8")
		versionStatus := 200
		if unavailable {
			versionStatus = 503
		}
		tikaResponse(t, r, httptest.NewRequest(http.MethodGet, "/version", nil), versionStatus, "text/plain; charset=utf-8")
	}
}

func TestNativePDFTikaConfiguredMode(t *testing.T) {
	opts := document.DefaultPDFOptions()
	opts.Mode = "force"
	r := tikaRouter(document.NewServiceWithPDF(&documentEngine{}, document.DefaultLimits(), &handlerPDFBackend{}, opts))
	tikaResponse(t, r, tikaRequest([]byte("%PDF-1.7"), ""), 422, "text/plain; charset=utf-8")
	// JSON's explicit auto default is independent from the Tika server default.
	documentResponse(t, r, documentMultipart(t, documentPart{"file", "input.pdf", []byte("%PDF-1.7")}), 200)
}
