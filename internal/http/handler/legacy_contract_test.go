package handler_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"

	"ocr_api/internal/http/handler"
	"ocr_api/internal/http/router"
)

type legacyStub struct {
	text                      string
	slide                     map[string]interface{}
	image, target, background []byte
	simpleTarget              bool
}

func (s *legacyStub) Recognize(_ context.Context, data []byte, _ bool, _ string, _ bool) (string, []float32, error) {
	s.image = append([]byte(nil), data...)
	return s.text, nil, nil
}
func (s *legacyStub) SlideMatch(_ context.Context, target, background []byte, simple bool) (map[string]interface{}, error) {
	s.target, s.background = append([]byte(nil), target...), append([]byte(nil), background...)
	s.simpleTarget = simple
	return s.slide, nil
}
func (*legacyStub) Close() error { return nil }

func TestLegacyCapturedContract(t *testing.T) {
	raw, err := os.ReadFile("../../../docs/deeptutor-ocr-legacy-baseline.json")
	if err != nil {
		t.Fatal(err)
	}
	var baseline map[string]json.RawMessage
	if err := json.Unmarshal(raw, &baseline); err != nil {
		t.Fatal(err)
	}
	type snapshot struct {
		Status int                    `json:"http_status"`
		Body   map[string]interface{} `json:"body"`
	}
	load := func(name string) snapshot {
		t.Helper()
		var s snapshot
		if err := json.Unmarshal(baseline[name], &s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	ocr := load("ocr_file")
	slide := load("slide_success")
	stub := &legacyStub{text: ocr.Body["data"].(string), slide: slide.Body["data"].(map[string]interface{})}
	r := router.New(handler.NewOCRHandler(stub))
	fixture, err := os.ReadFile("../../../captcha1.png")
	if err != nil {
		t.Fatal(err)
	}
	var wantHash string
	if err := json.Unmarshal(baseline["fixture_sha256"], &wantHash); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(fixture)
	if hex.EncodeToString(sum[:]) != wantHash {
		t.Fatal("OCR fixture no longer matches captured baseline")
	}
	for _, tc := range []struct {
		name string
		req  func() *http.Request
	}{
		{"health", func() *http.Request { return httptest.NewRequest("GET", "/health", nil) }},
		{"ocr_file", func() *http.Request {
			r := documentMultipart(t, documentPart{"file", "captcha1.png", fixture})
			r.URL.Path = "/ocr"
			return r
		}},
		{"ocr_base64", func() *http.Request {
			r := documentMultipart(t, documentPart{"image", "", []byte(base64.StdEncoding.EncodeToString(fixture))})
			r.URL.Path = "/ocr"
			return r
		}},
		{"ocr_base64_urlencoded", func() *http.Request {
			r := documentForm(map[string][]string{"image": {base64.StdEncoding.EncodeToString(fixture)}})
			r.URL.Path = "/ocr"
			return r
		}},
		{"ocr_missing", func() *http.Request { return httptest.NewRequest("POST", "/ocr", nil) }},
		{"slide_missing", func() *http.Request { return httptest.NewRequest("POST", "/slide_match", nil) }},
		{"slide_success", func() *http.Request {
			target, err := os.ReadFile("../../../jigsaw.png")
			if err != nil {
				t.Fatal(err)
			}
			background, err := os.ReadFile("../../../original.png")
			if err != nil {
				t.Fatal(err)
			}
			r := documentMultipart(t, documentPart{"target_file", "target.png", target}, documentPart{"background_file", "background.png", background}, documentPart{"simple_target", "", []byte("true")})
			r.URL.Path = "/slide_match"
			return r
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			want := load(tc.name)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, tc.req())
			body, err := io.ReadAll(w.Result().Body)
			if err != nil {
				t.Fatal(err)
			}
			var got map[string]interface{}
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatal(err)
			}
			if w.Code != want.Status || !reflect.DeepEqual(got, want.Body) {
				t.Fatalf("captured contract mismatch: status %d body %s; want %+v", w.Code, body, want)
			}
		})
	}
	if !reflect.DeepEqual(stub.image, fixture) {
		t.Fatal("legacy OCR changed uploaded bytes")
	}
	var slideHashes map[string]string
	if err := json.Unmarshal(baseline["slide_fixture_sha256"], &slideHashes); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"target_file": stub.target, "background_file": stub.background} {
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != slideHashes[name] {
			t.Fatalf("%s no longer matches captured fixture", name)
		}
	}
	if !stub.simpleTarget {
		t.Fatal("legacy slider dropped simple_target")
	}
}
