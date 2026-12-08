//go:build document_integration

package document

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativePDFRealService(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	backend, err := NewPopplerBackend(filepath.Join(root, "tools/poppler"))
	if err != nil {
		t.Fatalf("real pinned PDF tools required: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(root, "testdata/document/manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Cases []struct {
			ID, Path, Kind, SHA256 string
			Pages                  []struct{ Text, Method string }
		}
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	opts := DefaultPDFOptions()
	opts.TempDir = t.TempDir()
	engine := validEngine()
	svc := NewServiceWithPDF(engine, DefaultLimits(), backend, opts)
	defer svc.Close()
	seen := 0
	for _, fixture := range manifest.Cases {
		if fixture.Kind != "pdf" {
			continue
		}
		seen++
		t.Run(fixture.ID, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(root, "testdata/document", filepath.FromSlash(fixture.Path)))
			if err != nil {
				t.Fatal(err)
			}
			hash := sha256.Sum256(data)
			if hex.EncodeToString(hash[:]) != fixture.SHA256 {
				t.Fatal("fixture changed")
			}
			result, err := svc.Parse(context.Background(), Request{Data: data, FileName: "../../原生.pdf", ReturnBoxes: true})
			if fixture.ID == "encrypted" || fixture.ID == "corrupt" {
				if KindOf(err) != Unprocessable || result.PageCount != 0 {
					t.Fatalf("non-native input leaked partial result: pages=%d err=%v", result.PageCount, err)
				}
				return
			}
			if err != nil || result.PageCount != len(fixture.Pages) {
				t.Fatalf("native pages=%d err=%v", result.PageCount, err)
			}
			if fixture.ID != "native_text" {
				for i, page := range result.Pages {
					if page.Page != i+1 || page.Method != fixture.Pages[i].Method || (page.Method == "text_layer" && page.Text != fixture.Pages[i].Text) {
						t.Fatalf("page strategy/order drift: %+v", page)
					}
				}
				return
			}
			texts := make([]string, len(result.Pages))
			for i, page := range result.Pages {
				if page.Text != fixture.Pages[i].Text || page.Method != "text_layer" || page.Page != i+1 || page.Width != 1778 || page.Height != 500 {
					t.Fatalf("page %d result=%+v", i+1, page)
				}
				texts[i] = page.Text
				for _, line := range page.Lines {
					if line.Score != nil || line.Box != nil {
						t.Fatalf("fabricated native score/box: %+v", line)
					}
				}
			}
			if result.Text != strings.Join(texts, "\n\n") || !strings.Contains(result.Markdown, "## Page 2") {
				t.Fatal("page boundary lost")
			}
		})
	}
	if seen != 7 || engine.calls.Load() != 4 {
		t.Fatalf("PDF cases=%d OCR calls=%d", seen, engine.calls.Load())
	}
	files, err := os.ReadDir(opts.TempDir)
	if err != nil || len(files) != 0 {
		t.Fatalf("private job cleanup files=%v err=%v", files, err)
	}
}
