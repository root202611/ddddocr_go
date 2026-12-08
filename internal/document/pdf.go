package document

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type PDFPageInfo struct {
	Page         int
	WidthPoints  float64
	HeightPoints float64
	Rotation     int
	HasRaster    bool
}

type PDFInfo struct {
	Encrypted bool
	Pages     []PDFPageInfo
}

// PDFBackend operates only on the service's private, fixed-name files.
type PDFBackend interface {
	Inspect(context.Context, string, int) (PDFInfo, error)
	ExtractText(context.Context, string, int) (string, error)
	RenderPage(context.Context, string, int, int, string, int64) error
}

type PDFOptions struct {
	DPI          int
	Mode         string
	MaxTempBytes int64
	TempDir      string
}

func DefaultPDFOptions() PDFOptions {
	return PDFOptions{DPI: 200, Mode: "auto", MaxTempBytes: 256 << 20}
}

func NewServiceWithPDF(engine Engine, limits Limits, backend PDFBackend, options PDFOptions) *Service {
	s := NewService(engine, limits)
	s.pdf, s.pdfOptions = backend, options
	s.valid = s.valid && backend != nil && options.DPI >= 100 && options.DPI <= 300 && (options.Mode == "auto" || options.Mode == "force") && options.MaxTempBytes > 0 && options.MaxTempBytes <= 256<<20 && limits.MaxPages <= 20
	return s
}

func (j *Job) parsePDF(req Request) (result Result, err error) {
	s, ctx := j.service, j.ctx
	defer func() {
		if KindOf(err) == Unavailable {
			s.mu.Lock()
			s.valid = false
			s.mu.Unlock()
		}
	}()
	o := s.pdfOptions
	if int64(len(req.Data)) > o.MaxTempBytes {
		return Result{}, Fail(TooLarge, "PDF temporary budget exceeded", nil)
	}
	dir, err := os.MkdirTemp(o.TempDir, "ocr-document-")
	if err != nil {
		return Result{}, Fail(Unavailable, "cannot create PDF workspace", err)
	}
	defer func() {
		if cleanup := os.RemoveAll(dir); cleanup != nil {
			result = Result{}
			err = Fail(Internal, "cannot remove PDF workspace", cleanup)
		}
	}()
	path := filepath.Join(dir, "input.pdf")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Result{}, Fail(Unavailable, "cannot persist PDF", err)
	}
	_, writeErr := io.Copy(file, &imageContextReader{ctx, bytes.NewReader(req.Data)})
	closeErr := file.Close()
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if writeErr != nil || closeErr != nil {
		return Result{}, Fail(Unavailable, "cannot persist PDF", fmt.Errorf("write: %v; close: %v", writeErr, closeErr))
	}
	maxPages := req.MaxPages
	if maxPages == 0 {
		maxPages = s.limits.MaxPages
	}
	info, err := s.pdf.Inspect(ctx, path, maxPages)
	if err != nil {
		return Result{}, err
	}
	if info.Encrypted || len(info.Pages) == 0 {
		return Result{}, Fail(Unprocessable, "invalid or encrypted PDF", nil)
	}
	if len(info.Pages) > maxPages {
		return Result{}, Fail(TooLarge, "PDF page limit exceeded", nil)
	}
	pages := make([]Page, len(info.Pages))
	for i, p := range info.Pages {
		if p.Page != i+1 {
			return Result{}, Fail(Unprocessable, "invalid PDF page order", nil)
		}
		w, h, err := pdfPixelSize(p, o.DPI, s.limits.MaxImagePixels)
		if err != nil {
			return Result{}, err
		}
		pages[i] = Page{Page: i + 1, Width: w, Height: h, Method: "text_layer", Lines: []Line{}}
	}
	mode := req.OCRMode
	if mode == "" {
		mode = o.Mode
	}
	if mode == "force" {
		return Result{}, Fail(Unprocessable, "PDF OCR is not implemented in this phase", nil)
	}
	for _, p := range info.Pages {
		if p.HasRaster {
			return Result{}, Fail(Unprocessable, "raster PDF pages require OCR", nil)
		}
	}
	var textBytes int64
	lineCount := 0
	for i := range pages {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		raw, err := s.pdf.ExtractText(ctx, path, i+1)
		if err != nil {
			return Result{}, err
		}
		textBytes += int64(len(raw))
		if textBytes > 32<<20 {
			return Result{}, Fail(TooLarge, "PDF extracted text exceeds document limit", nil)
		}
		if !utf8.ValidString(raw) {
			return Result{}, Fail(Unprocessable, "invalid PDF text encoding", nil)
		}
		// Poppler's final LF is a page terminator, not an extra content line.
		text := strings.TrimSuffix(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
		valid, err := validNativeText(ctx, text)
		if err != nil {
			return Result{}, err
		}
		if strings.TrimSpace(text) == "" {
			remaining := min(int64(128<<20), o.MaxTempBytes-int64(len(req.Data)))
			if remaining <= 0 {
				return Result{}, Fail(TooLarge, "PDF temporary budget exceeded", nil)
			}
			out := filepath.Join(dir, fmt.Sprintf("blank-%d.png", i+1))
			if err := s.pdf.RenderPage(ctx, path, i+1, o.DPI, out, remaining); err != nil {
				return Result{}, err
			}
			imageFile, err := os.Open(out)
			if err != nil {
				return Result{}, Fail(Unavailable, "cannot read PDF render", err)
			}
			data, readErr := io.ReadAll(io.LimitReader(&pdfContextReader{ctx, imageFile}, remaining+1))
			closeErr := imageFile.Close()
			if readErr != nil {
				return Result{}, readErr
			}
			if closeErr != nil {
				return Result{}, Fail(Unavailable, "cannot close PDF render", closeErr)
			}
			if int64(len(data)) > remaining {
				return Result{}, Fail(TooLarge, "PDF render exceeds temporary budget", nil)
			}
			img, err := DecodeImage(ctx, data, s.limits.MaxImagePixels)
			if err != nil {
				return Result{}, err
			}
			if math.Abs(float64(img.Bounds().Dx()-pages[i].Width)) > 1 || math.Abs(float64(img.Bounds().Dy()-pages[i].Height)) > 1 {
				return Result{}, Fail(Unprocessable, "PDF render dimensions differ from metadata", nil)
			}
			blank, err := blankImage(ctx, img)
			if err != nil {
				return Result{}, err
			}
			if err := os.Remove(out); err != nil {
				return Result{}, Fail(Internal, "cannot remove PDF render", err)
			}
			if !blank {
				return Result{}, Fail(Unprocessable, "nonblank PDF page requires OCR", nil)
			}
			continue
		}
		if !valid {
			return Result{}, Fail(Unprocessable, "PDF text requires OCR", nil)
		}
		lineCount += strings.Count(text, "\n") + 1
		if lineCount > 100000 {
			return Result{}, Fail(TooLarge, "PDF text line limit exceeded", nil)
		}
		pages[i].Text = text
		for _, line := range strings.Split(text, "\n") {
			pages[i].Lines = append(pages[i].Lines, Line{Text: line, includeBox: req.ReturnBoxes})
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return assembleNativePDFResult(ctx, pages, j.started)
}

func assembleNativePDFResult(ctx context.Context, pages []Page, started time.Time) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	texts, markdown := make([]string, len(pages)), make([]string, len(pages))
	for i, p := range pages {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		texts[i] = p.Text
		markdown[i] = fmt.Sprintf("## Page %d", i+1)
		if p.Text != "" {
			lines := strings.Split(p.Text, "\n")
			for n := range lines {
				lines[n] = escapeMarkdown(lines[n])
			}
			markdown[i] += "\n\n" + strings.Join(lines, "\n")
		}
	}
	result := Result{Text: strings.Join(texts, "\n\n"), Markdown: strings.Join(markdown, "\n\n"), PageCount: len(pages), ElapsedMS: time.Since(started).Milliseconds(), Pages: pages}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return Result{}, context.DeadlineExceeded
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return result, nil
}

func pdfPixelSize(p PDFPageInfo, dpi int, maxPixels int64) (int, int, error) {
	if p.WidthPoints <= 0 || p.HeightPoints <= 0 || math.IsNaN(p.WidthPoints) || math.IsNaN(p.HeightPoints) || math.IsInf(p.WidthPoints, 0) || math.IsInf(p.HeightPoints, 0) || (p.Rotation != 0 && p.Rotation != 90 && p.Rotation != 180 && p.Rotation != 270) {
		return 0, 0, Fail(Unprocessable, "invalid PDF dimensions or rotation", nil)
	}
	w, h := math.Ceil(p.WidthPoints*float64(dpi)/72), math.Ceil(p.HeightPoints*float64(dpi)/72)
	if math.IsInf(w, 0) || math.IsInf(h, 0) || w < 1 || h < 1 || w > float64(maxPixels)/h {
		return 0, 0, Fail(TooLarge, "PDF page pixel limit exceeded", nil)
	}
	if p.Rotation == 90 || p.Rotation == 270 {
		w, h = h, w
	}
	return int(w), int(h), nil
}

func validNativeText(ctx context.Context, text string) (bool, error) {
	meaningful := false
	checked := -4096
	for i, r := range text {
		if i-checked >= 4096 {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			checked = i
		}
		if r == utf8.RuneError || unicode.Is(unicode.Co, r) || (unicode.IsControl(r) && r != '\n' && r != '\t') {
			return false, Fail(Unprocessable, "PDF text requires OCR", nil)
		}
		meaningful = meaningful || unicode.IsLetter(r) || unicode.IsNumber(r)
	}
	return meaningful, nil
}

type pdfContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r *pdfContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}
