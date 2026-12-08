package document

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"math"
	"strings"
	"sync"
	"time"
)

type Service struct {
	mu         sync.Mutex
	engine     Engine
	limits     Limits
	slots      chan struct{}
	jobs       sync.WaitGroup
	closed     bool
	valid      bool
	closeOnce  sync.Once
	closeErr   error
	pdf        PDFBackend
	pdfOptions PDFOptions
}

type Job struct {
	mu      sync.Mutex
	service *Service
	ctx     context.Context
	cancel  context.CancelFunc
	started time.Time
	closed  bool
	parsed  bool
	format  string
	pages   int
}

func NewService(engine Engine, limits Limits) *Service {
	valid := limits.MaxFileBytes > 0 && limits.MaxRequestBytes >= limits.MaxFileBytes && limits.MaxImagePixels > 0 && limits.MaxImagePixels <= 25000000 && limits.MaxPages > 0 && limits.Concurrency > 0 && limits.Concurrency <= 16 && limits.Timeout > 0
	s := &Service{engine: engine, limits: limits, valid: valid}
	if valid {
		s.slots = make(chan struct{}, limits.Concurrency)
	}
	return s
}
func (s *Service) Ready() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.valid && s.engine != nil && !s.closed
}
func (s *Service) Limits() Limits { return s.limits }

func (s *Service) Acquire(ctx context.Context) (*Job, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.valid || s.engine == nil || s.closed {
		return nil, Fail(Unavailable, "document OCR unavailable", nil)
	}
	select {
	case s.slots <- struct{}{}:
	default:
		return nil, Fail(Busy, "document OCR busy", nil)
	}
	s.jobs.Add(1)
	jobCtx, cancel := context.WithTimeout(ctx, s.limits.Timeout)
	return &Job{service: s, ctx: jobCtx, cancel: cancel, started: time.Now()}, nil
}

func (s *Service) Parse(ctx context.Context, req Request) (Result, error) {
	j, err := s.Acquire(ctx)
	if err != nil {
		return Result{}, err
	}
	defer j.Close()
	return j.Parse(req)
}
func (s *Service) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.jobs.Wait()
		if s.engine != nil {
			s.closeErr = s.engine.Close()
		}
	})
	return s.closeErr
}
func (j *Job) Context() context.Context { return j.ctx }

// Metadata reports only detected format and known page count, never content.
// A zero count means inspection has not established the page count yet.
func (j *Job) Metadata() (string, int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.format, j.pages
}

func (j *Job) Close() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return
	}
	j.closed = true
	j.cancel()
	<-j.service.slots
	j.service.jobs.Done()
}
func (j *Job) Parse(req Request) (Result, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.parsed {
		return Result{}, Fail(InvalidInput, "document job already used", nil)
	}
	j.parsed = true
	switch {
	case bytes.HasPrefix(req.Data, []byte("%PDF-")):
		j.format = "pdf"
	case bytes.HasPrefix(req.Data, []byte("\x89PNG\r\n\x1a\n")):
		j.format, j.pages = "png", 1
	case bytes.HasPrefix(req.Data, []byte{0xff, 0xd8}):
		j.format, j.pages = "jpeg", 1
	default:
		j.format = "unknown"
	}
	if err := j.ctx.Err(); err != nil {
		return Result{}, err
	}
	l := j.service.limits
	if req.MaxPages < 0 || req.MaxPages > l.MaxPages || (req.OCRMode != "" && req.OCRMode != "auto" && req.OCRMode != "force") {
		return Result{}, Fail(InvalidInput, "invalid document options", nil)
	}
	if int64(len(req.Data)) > l.MaxFileBytes {
		return Result{}, Fail(TooLarge, "document file exceeds size limit", nil)
	}
	if bytes.HasPrefix(req.Data, []byte("%PDF-")) {
		if req.ImageOnly || j.service.pdf == nil {
			return Result{}, Fail(Unsupported, "PDF is not available for this input", nil)
		}
		return j.parsePDF(req)
	}
	img, err := DecodeImage(j.ctx, req.Data, l.MaxImagePixels)
	if err != nil {
		return Result{}, err
	}
	page, err := j.service.recognizeImagePage(j.ctx, img, 1, req.ReturnBoxes)
	if err != nil {
		return Result{}, err
	}
	return Result{Text: page.Text, Markdown: page.markdown, PageCount: 1, ElapsedMS: time.Since(j.started).Milliseconds(), Pages: []Page{page}}, nil
}

func (s *Service) recognizeImagePage(ctx context.Context, img *image.NRGBA, pageNumber int, returnBoxes bool) (Page, error) {
	blank, err := blankImage(ctx, img)
	if err != nil {
		return Page{}, err
	}
	lines := []Line{}
	if !blank {
		lines, err = s.engine.Recognize(ctx, img)
		if err != nil {
			return Page{}, err
		}
		if len(lines) == 0 {
			return Page{}, Fail(Unprocessable, "nonblank image contains no recognized text", nil)
		}
	}
	if err = ctx.Err(); err != nil {
		return Page{}, err
	}
	copyLines := make([]Line, len(lines))
	texts := make([]string, len(lines))
	for index, line := range lines {
		if strings.TrimSpace(line.Text) == "" {
			return Page{}, Fail(Unprocessable, "nonblank image contains no effective recognized text", nil)
		}
		if line.Text == "" || line.Score == nil || math.IsNaN(*line.Score) || math.IsInf(*line.Score, 0) || *line.Score < 0 || *line.Score > 1 {
			return Page{}, Fail(Internal, "invalid recognition result", nil)
		}
		copyLines[index] = line
		copyLines[index].includeBox = false
		if returnBoxes {
			if line.Box == nil {
				return Page{}, Fail(Internal, "recognition coordinates missing", nil)
			}
			box := *line.Box
			for _, point := range box {
				if !finitePoint(point) || point[0] < 0 || point[1] < 0 || point[0] > float64(img.Bounds().Dx()) || point[1] > float64(img.Bounds().Dy()) {
					return Page{}, Fail(Internal, "invalid recognition coordinates", nil)
				}
			}
			copyLines[index].Box = &box
		} else {
			copyLines[index].Box = nil
		}
		score := *line.Score
		copyLines[index].Score = &score
		texts[index] = line.Text
	}
	text := strings.Join(texts, "\n")
	page := Page{Page: pageNumber, Width: img.Bounds().Dx(), Height: img.Bounds().Dy(), Method: "ocr", Text: text, Lines: copyLines, markdown: pageMarkdownFor(pageNumber, lines)}
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
	return page, nil
}

func finitePoint(p Point) bool {
	return !math.IsNaN(p[0]) && !math.IsNaN(p[1]) && !math.IsInf(p[0], 0) && !math.IsInf(p[1], 0)
}

func blankImage(ctx context.Context, img *image.NRGBA) (bool, error) {
	budget := int64(img.Bounds().Dx()) * int64(img.Bounds().Dy()) / 100000
	var ink int64
	for y := 0; y < img.Bounds().Dy(); y++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		for x := 0; x < img.Bounds().Dx(); x++ {
			i := y*img.Stride + x*4
			if min(img.Pix[i], img.Pix[i+1], img.Pix[i+2]) < 245 {
				ink++
				if ink > budget {
					return false, nil
				}
			}
		}
	}
	return true, nil
}

func pageMarkdown(lines []Line) string {
	return pageMarkdownFor(1, lines)
}

func pageMarkdownFor(page int, lines []Line) string {
	title := fmt.Sprintf("## Page %d", page)
	if len(lines) == 0 {
		return title
	}
	parts := make([]string, 0, len(lines))
	for i, line := range lines {
		if i > 0 && line.Box != nil && lines[i-1].Box != nil {
			previous, current := *lines[i-1].Box, *line.Box
			prevHeight := math.Hypot(previous[3][0]-previous[0][0], previous[3][1]-previous[0][1])
			curHeight := math.Hypot(current[3][0]-current[0][0], current[3][1]-current[0][1])
			height := math.Max(prevHeight, curHeight)
			gap := current[0][1] - previous[3][1]
			if height > 0 && (gap > height*2 || (current[0][0]-previous[0][0] > height*1.5 && gap > height*.5)) {
				parts = append(parts, "")
			}
		}
		parts = append(parts, escapeMarkdown(line.Text))
	}
	return title + "\n\n" + strings.Join(parts, "\n")
}
func escapeMarkdown(text string) string {
	text = strings.NewReplacer("\\", "\\\\", "`", "\\`", "*", "\\*", "_", "\\_", "[", "\\[", "]", "\\]", "<", "\\<", ">", "\\>", "|", "\\|", "#", "\\#").Replace(text)
	trimmed := strings.TrimLeft(text, " ")
	if strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "+ ") {
		offset := len(text) - len(trimmed)
		text = text[:offset] + "\\" + text[offset:]
	}
	for i, r := range trimmed {
		if r >= '0' && r <= '9' {
			continue
		}
		if (r == '.' || r == ')') && i > 0 && i+1 < len(trimmed) && trimmed[i+1] == ' ' {
			offset := len(text) - len(trimmed) + i
			text = text[:offset] + "\\" + text[offset:]
		}
		break
	}
	return text
}
