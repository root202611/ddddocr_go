//go:build document_integration

package handler_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ocr_api/internal/document"
	"ocr_api/internal/http/handler"
	"ocr_api/internal/http/router"
	"ocr_api/internal/onnx"
)

func TestNativeDocumentHTTP(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := onnx.NewRuntime(filepath.Join(root, "onnxruntime.dll"))
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	legacy, err := onnx.NewRecognizerWithRuntime(rt, filepath.Join(root, "common_old.onnx"), filepath.Join(root, "common_old.charset.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	engine, err := onnx.NewDocumentRecognizer(rt, filepath.Join(root, "models/document/ch_PP-OCRv5_mobile_det.onnx"), filepath.Join(root, "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx"), filepath.Join(root, "models/document/ppocrv5_dict.txt"), 25000000)
	if err != nil {
		t.Fatal(err)
	}
	svc := document.NewService(engine, document.DefaultLimits())
	defer svc.Close()
	server := httptest.NewServer(router.New(handler.NewOCRHandler(legacy), handler.NewDocumentHandler(svc)))
	defer server.Close()
	data, err := os.ReadFile(filepath.Join(root, "testdata/document/images/mixed.png"))
	if err != nil {
		t.Fatal(err)
	}
	var expected string
	for _, boxes := range []bool{true, false} {
		var response *http.Response
		if boxes {
			var body bytes.Buffer
			form := multipart.NewWriter(&body)
			part, err := form.CreateFormFile("file", "中文.png")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = part.Write(data)
			_ = form.WriteField("return_boxes", "true")
			_ = form.Close()
			response, err = http.Post(server.URL+"/ocr/document", form.FormDataContentType(), &body)
		} else {
			response, err = http.PostForm(server.URL+"/ocr/document", url.Values{"image": {"data:image/png;base64," + base64.StdEncoding.EncodeToString(data)}})
		}
		if err != nil {
			t.Fatal(err)
		}
		payload, err := io.ReadAll(response.Body)
		_ = response.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != 200 {
			t.Fatalf("HTTP %d: %s", response.StatusCode, payload)
		}
		var result struct {
			Code int
			Data document.Result
		}
		if err = json.Unmarshal(payload, &result); err != nil {
			t.Fatal(err)
		}
		if result.Code != 200 || result.Data.PageCount != 1 || len(result.Data.Pages[0].Lines) != 3 || !strings.Contains(result.Data.Text, "We planted three seeds") {
			t.Fatalf("bad native result: %s", payload)
		}
		if boxes {
			expected = result.Data.Text
		} else if result.Data.Text != expected {
			t.Fatal("file/base64 results differ")
		}
		for _, line := range result.Data.Pages[0].Lines {
			if (line.Box != nil) != boxes || line.Score == nil || *line.Score <= 0 || *line.Score > 1 {
				t.Fatalf("box/score mismatch: %+v", line)
			}
		}
	}
	pdf, err := os.ReadFile(filepath.Join(root, "testdata/document/pdfs/scanned.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.PostForm(server.URL+"/ocr/document", url.Values{"image": {base64.StdEncoding.EncodeToString(pdf)}})
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != 415 {
		t.Fatalf("PDF status %d", response.StatusCode)
	}
	for _, path := range []string{"/health", "/version", "/tika"} {
		response, err = http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		wanted := 404
		if path == "/health" {
			wanted = 200
		}
		if response.StatusCode != wanted {
			t.Fatalf("%s status %d", path, response.StatusCode)
		}
	}
	// A failed new-model initialization must leave the old runtime/session usable.
	if _, err = onnx.NewDocumentRecognizer(rt, "missing.onnx", "missing.onnx", "missing.txt", 25000000); err == nil {
		t.Fatal("missing model accepted")
	}
	captcha, err := os.ReadFile(filepath.Join(root, "captcha1.png"))
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := legacy.Recognize(context.Background(), captcha, false, "", false)
	if err != nil || old != "MtJe" {
		t.Fatalf("document initialization broke legacy: %q %v", old, err)
	}
}
