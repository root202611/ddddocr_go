//go:build document_integration

package document

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestPopplerRealRejectsSyntaxErrorWithZeroExit(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewPopplerBackend(filepath.Join(root, "tools", "poppler"))
	if err != nil {
		t.Fatal(err)
	}
	// Valid xref/length and native text, but an unterminated trailing string.
	content := "BT /F1 12 Tf 20 50 Td (safe prefix) Tj ET\nBT (unterminated\n"
	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.4\n")
	offsets := []int{0}
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "<< /Type /Pages /Kids [3 0 R] /Count 1 >>", "<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>", "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>", fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(content), content)}
	for i, object := range objects {
		offsets = append(offsets, pdf.Len())
		fmt.Fprintf(&pdf, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := pdf.Len()
	fmt.Fprintf(&pdf, "xref\n0 %d\n0000000000 65535 f \n", len(offsets))
	for _, offset := range offsets[1:] {
		fmt.Fprintf(&pdf, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&pdf, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(offsets), xref)
	path := filepath.Join(t.TempDir(), "input.pdf")
	if err = os.WriteFile(path, pdf.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []struct {
		name string
		call func() error
	}{{"inspect", func() error { _, e := b.Inspect(context.Background(), path, 20); return e }}, {"text", func() error { _, e := b.ExtractText(context.Background(), path, 1); return e }}, {"render", func() error {
		return b.RenderPage(context.Background(), path, 1, 72, filepath.Join(filepath.Dir(path), "blank-1.png"), 1<<20)
	}}} {
		t.Run(operation.name, func(t *testing.T) {
			if e := operation.call(); KindOf(e) != Unprocessable {
				t.Fatalf("corrupt PDF accepted: %v", e)
			}
		})
	}
}

// This suite deliberately fails, rather than skips, without qualified tools.
func TestPopplerRealFixtures(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewPopplerBackend(filepath.Join(root, "tools", "poppler"))
	if err != nil {
		t.Fatalf("real pinned Poppler required: %v", err)
	}
	for _, relative := range []string{"Library", filepath.Join("Library", "bin")} {
		other, e := NewPopplerBackend(filepath.Join(root, "tools", "poppler", relative))
		if e != nil || other.exeDir != b.exeDir {
			t.Fatalf("tool directory %s: %v", relative, e)
		}
	}
	raw, err := os.ReadFile(filepath.Join(root, "testdata", "document", "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest struct {
		Cases []struct {
			ID, Path, Kind, SHA256 string
			ExpectError            string `json:"expect_error"`
			Pages                  []struct {
				Text, Method string
				Blank        bool
			}
		}
	}
	if err = json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	wantRaster := map[string][]bool{"native_text": {false, false}, "scanned": {true}, "same_page_mixed": {true}, "mixed_pages": {false, true}, "blank_page": {false, false, true}}
	seen := 0
	for _, fixture := range manifest.Cases {
		if fixture.Kind != "pdf" {
			continue
		}
		seen++
		t.Run(fixture.ID, func(t *testing.T) {
			bytes, e := os.ReadFile(filepath.Join(root, "testdata", "document", filepath.FromSlash(fixture.Path)))
			if e != nil {
				t.Fatal(e)
			}
			digest := sha256.Sum256(bytes)
			if hex.EncodeToString(digest[:]) != fixture.SHA256 {
				t.Fatal("fixture hash mismatch")
			}
			path := filepath.Join(t.TempDir(), "input.pdf")
			if e = os.WriteFile(path, bytes, 0600); e != nil {
				t.Fatal(e)
			}
			info, e := b.Inspect(context.Background(), path, 20)
			if fixture.ExpectError != "" {
				if KindOf(e) != Unprocessable {
					t.Fatalf("expected422: info=%+v err=%v", info, e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if len(info.Pages) != len(fixture.Pages) {
				t.Fatalf("pages=%d", len(info.Pages))
			}
			raster := make([]bool, len(info.Pages))
			for i, page := range info.Pages {
				raster[i] = page.HasRaster
				if page.WidthPoints <= 0 || page.HeightPoints <= 0 || page.Page != i+1 {
					t.Fatalf("page=%+v", page)
				}
				text, e := b.ExtractText(context.Background(), path, i+1)
				if e != nil {
					t.Fatal(e)
				}
				expected := fixture.Pages[i]
				if expected.Method == "text_layer" && !expected.Blank {
					if text != expected.Text {
						t.Fatalf("native text mismatch page%d: %q", i+1, text)
					}
				} else if fixture.ID != "same_page_mixed" && strings.TrimSpace(text) != "" {
					t.Fatalf("unexpected text=%q", text)
				}
				if expected.Blank {
					out := filepath.Join(filepath.Dir(path), "blank-"+strconv.Itoa(i+1)+".png")
					if e = b.RenderPage(context.Background(), path, i+1, 120, out, 8<<20); e != nil {
						t.Fatal(e)
					}
					f, e := os.Open(out)
					if e != nil {
						t.Fatal(e)
					}
					img, e := png.Decode(f)
					_ = f.Close()
					if e != nil {
						t.Fatal(e)
					}
					bounds := img.Bounds()
					if bounds.Dx() != 1067 || bounds.Dy() != 300 {
						t.Fatalf("render dimensions=%v", bounds)
					}
					for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
						for x := bounds.Min.X; x < bounds.Max.X; x++ {
							r, g, bl, _ := img.At(x, y).RGBA()
							if r != 65535 || g != 65535 || bl != 65535 {
								t.Fatal("blank page has nonwhite pixel")
							}
						}
					}
				}
			}
			if !reflect.DeepEqual(raster, wantRaster[fixture.ID]) {
				t.Fatalf("raster=%v", raster)
			}
		})
	}
	if seen != 7 {
		t.Fatalf("expected seven PDF fixtures, got%d", seen)
	}
}
