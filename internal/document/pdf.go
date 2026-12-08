package document

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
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
	j.pages = len(info.Pages)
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
	var extractedBytes, resultBytes int64
	extractedLines := 0
	lineCount := 0
	for i := range pages {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		needsRaster := mode == "force" || info.Pages[i].HasRaster
		if !needsRaster {
			raw, extractErr := s.pdf.ExtractText(ctx, path, i+1)
			if extractErr != nil && !errors.Is(extractErr, errPDFTextEncoding) {
				return Result{}, extractErr
			}
			extractedSize := int64(len(raw))
			var encodingError *pdfTextEncodingError
			if errors.As(extractErr, &encodingError) && encodingError.size > extractedSize {
				extractedSize = encodingError.size
			}
			extractedBytes += extractedSize
			if extractedBytes > 32<<20 {
				return Result{}, Fail(TooLarge, "PDF extracted text exceeds document limit", nil)
			}
			text := strings.TrimSuffix(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
			rawLines := 0
			if text != "" {
				rawLines = strings.Count(text, "\n") + 1
			}
			if encodingError != nil && encodingError.lines > rawLines {
				rawLines = encodingError.lines
			}
			extractedLines += rawLines
			if extractedLines > 100000 {
				return Result{}, Fail(TooLarge, "PDF extracted text line limit exceeded", nil)
			}
			valid := false
			if extractErr == nil && utf8.ValidString(text) {
				var qualityErr error
				valid, qualityErr = validNativeText(ctx, text)
				if qualityErr != nil && KindOf(qualityErr) != Unprocessable {
					return Result{}, qualityErr
				}
			}
			needsRaster = !valid
			if valid {
				if lineCount+strings.Count(text, "\n")+1 > 100000 || resultBytes+int64(len(text)) > 32<<20 {
					return Result{}, Fail(TooLarge, "PDF text exceeds document output limit", nil)
				}
				pages[i].Text = text
				for _, line := range strings.Split(text, "\n") {
					pages[i].Lines = append(pages[i].Lines, Line{Text: line, includeBox: req.ReturnBoxes})
				}
			}
		}
		if needsRaster {
			page, err := s.recognizePDFPage(ctx, path, pages[i], int64(len(req.Data)), req.ReturnBoxes)
			if err != nil {
				return Result{}, err
			}
			pages[i] = page
		}
		resultBytes += int64(len(pages[i].Text))
		if resultBytes > 32<<20 {
			return Result{}, Fail(TooLarge, "PDF recognized text exceeds document limit", nil)
		}
		lineCount += len(pages[i].Lines)
		if lineCount > 100000 {
			return Result{}, Fail(TooLarge, "PDF text line limit exceeded", nil)
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	return assembleNativePDFResult(ctx, pages, j.started)
}

func (s *Service) recognizePDFPage(ctx context.Context, path string, page Page, inputBytes int64, returnBoxes bool) (Page, error) {
	img, err := s.renderPDFPage(ctx, path, page, inputBytes)
	if err != nil {
		return Page{}, err
	}
	page.Width, page.Height = img.Bounds().Dx(), img.Bounds().Dy()
	blank, err := blankImage(ctx, img)
	if err != nil {
		return Page{}, err
	}
	if blank {
		return page, nil
	}
	return s.recognizeImagePage(ctx, img, page.Page, returnBoxes)
}

func (s *Service) renderPDFPage(ctx context.Context, path string, page Page, inputBytes int64) (img *image.NRGBA, err error) {
	remaining := min(int64(128<<20), s.pdfOptions.MaxTempBytes-inputBytes)
	if remaining <= 0 {
		return nil, Fail(TooLarge, "PDF temporary budget exceeded", nil)
	}
	// Keep the adapter's fixed private output name; it is not a claimed page type.
	out := filepath.Join(filepath.Dir(path), fmt.Sprintf("blank-%d.png", page.Page))
	defer func() {
		if e := os.Remove(out); e != nil && !os.IsNotExist(e) {
			img = nil
			err = Fail(Internal, "cannot remove PDF render", e)
		}
	}()
	if err := s.pdf.RenderPage(ctx, path, page.Page, s.pdfOptions.DPI, out, remaining); err != nil {
		return nil, err
	}
	file, err := os.Open(out)
	if err != nil {
		return nil, Fail(Unavailable, "cannot read PDF render", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(&pdfContextReader{ctx, file}, remaining+1))
	closeErr := file.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, Fail(Unavailable, "cannot close PDF render", closeErr)
	}
	if int64(len(data)) > remaining {
		return nil, Fail(TooLarge, "PDF render exceeds temporary budget", nil)
	}
	img, err = DecodeImage(ctx, data, s.limits.MaxImagePixels)
	if err != nil {
		return nil, err
	}
	if math.Abs(float64(img.Bounds().Dx()-page.Width)) > 1 || math.Abs(float64(img.Bounds().Dy()-page.Height)) > 1 {
		return nil, Fail(Unprocessable, "PDF render dimensions differ from metadata", nil)
	}
	return img, nil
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
		if p.markdown != "" {
			markdown[i] = p.markdown
			continue
		}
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
