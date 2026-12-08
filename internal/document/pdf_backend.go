package document

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const popplerVersion = "26.09.0"
const popplerOutputLimit int64 = 32 << 20
const popplerRenderLimit int64 = 128 << 20

var errPDFTextEncoding = errors.New("PDF text encoding requires OCR")

type pdfTextEncodingError struct {
	size  int64
	lines int
}

func (e *pdfTextEncodingError) Error() string { return errPDFTextEncoding.Error() }
func (e *pdfTextEncodingError) Unwrap() error { return errPDFTextEncoding }

var popplerHashes = map[string]string{
	"pdfinfo":   "0824a83354a331469be7d0c2ab3691af46bef6ed89799cbdc5fb532dc4886c72",
	"pdftotext": "eedb0417a5a70eae7901151cb1a8902d7890187c4bd0535ca54e2c3924584db5",
	"pdftoppm":  "0c7853d56bc7a0679417b2f84d58608c1c381c4ec712b07c8e4e29d36582f67e",
	"pdfimages": "be80837821a99cbfcbb2f3fcf4f81d575993bfd09ea96db4837067a204a23088",
}

// PopplerBackend invokes only the hash-pinned, locally installed PDF tools.
// All mutable process state belongs to individual calls, not the backend.
type PopplerBackend struct {
	exeDir      string
	tools       map[string]string
	command     func(string, ...string) *exec.Cmd
	callTimeout time.Duration
	outputLimit int64
}

var _ PDFBackend = (*PopplerBackend)(nil)

func NewPopplerBackend(toolDir string) (*PopplerBackend, error) {
	return newPopplerBackend(toolDir, popplerHashes, exec.Command)
}

func newPopplerBackend(toolDir string, hashes map[string]string, command func(string, ...string) *exec.Cmd) (*PopplerBackend, error) {
	if strings.TrimSpace(toolDir) == "" {
		return nil, Fail(Unavailable, "PDF tools unavailable", errors.New("Poppler tool directory is empty"))
	}
	root, err := filepath.Abs(toolDir)
	if err != nil {
		return nil, Fail(Unavailable, "PDF tools unavailable", fmt.Errorf("resolve Poppler directory %q: %w", toolDir, err))
	}
	var dir string
	var candidateErrors []error
	for _, candidate := range []string{root, filepath.Join(root, "bin"), filepath.Join(root, "Library", "bin")} {
		path := filepath.Join(candidate, "pdfinfo.exe")
		st, e := os.Stat(path)
		if e == nil && st.Mode().IsRegular() {
			dir = candidate
			break
		}
		if e != nil {
			candidateErrors = append(candidateErrors, e)
		} else {
			candidateErrors = append(candidateErrors, fmt.Errorf("Poppler tool %q is not a regular file", path))
		}
	}
	if dir == "" {
		return nil, Fail(Unavailable, "PDF tools unavailable", fmt.Errorf("locate Poppler under %q: %w", root, errors.Join(candidateErrors...)))
	}
	b := &PopplerBackend{exeDir: dir, tools: make(map[string]string), command: command, callTimeout: 30 * time.Second, outputLimit: popplerOutputLimit}
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm", "pdfimages"} {
		path := filepath.Join(dir, tool+".exe")
		f, e := os.Open(path)
		if e != nil {
			return nil, Fail(Unavailable, "PDF tools unavailable", fmt.Errorf("open Poppler tool %q: %w", path, e))
		}
		st, e := f.Stat()
		if e != nil || !st.Mode().IsRegular() {
			_ = f.Close()
			if e == nil {
				e = errors.New("not a regular file")
			}
			return nil, Fail(Unavailable, "PDF tools unavailable", fmt.Errorf("stat Poppler tool %q: %w", path, e))
		}
		h := sha256.New()
		_, e = io.Copy(h, f)
		closeErr := f.Close()
		if e != nil || closeErr != nil {
			return nil, Fail(Unavailable, "PDF tool integrity check failed", fmt.Errorf("read Poppler tool %q for SHA-256: %w", path, errors.Join(e, closeErr)))
		}
		actual := hex.EncodeToString(h.Sum(nil))
		if actual != hashes[tool] {
			return nil, Fail(Unavailable, "PDF tool integrity check failed", fmt.Errorf("Poppler tool %q SHA-256 mismatch: got %s expected %s", path, actual, hashes[tool]))
		}
		b.tools[tool] = path
	}
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm", "pdfimages"} {
		out, stderr, e := b.run(context.Background(), tool, []string{"-v"}, "", 0)
		if e != nil {
			// Construction failure is unavailable even when its probe timed out.
			if errors.Is(e, context.DeadlineExceeded) || errors.Is(e, context.Canceled) {
				e = fmt.Errorf("startup deadline/cancellation: %v", e)
			}
			return nil, Fail(Unavailable, "PDF tool startup check failed", fmt.Errorf("Poppler tool %q -v: %w", b.tools[tool], e))
		}
		if !validPopplerVersion(tool, string(out)+"\n"+string(stderr)) {
			return nil, Fail(Unavailable, "PDF tool startup check failed", fmt.Errorf("Poppler tool %q version mismatch: expected %s", b.tools[tool], popplerVersion))
		}
	}
	return b, nil
}

func validPopplerVersion(tool, output string) bool {
	for line := range strings.Lines(output) {
		if strings.TrimSpace(line) == tool+" version "+popplerVersion {
			return true
		}
	}
	return false
}

func pdfFailure(kind Kind, message string) error { return Fail(kind, message, nil) }

// boundedPDFOutput never retains bytes beyond its cap. Overflow cancels the
// process; returning the full length lets exec's pipe copier finish normally.
type boundedPDFOutput struct {
	buf      bytes.Buffer
	limit    int64
	overflow func()
}

func (w *boundedPDFOutput) Write(p []byte) (int, error) {
	n := len(p)
	remaining := w.limit - int64(w.buf.Len())
	if int64(n) > remaining {
		if remaining > 0 {
			_, _ = w.buf.Write(p[:int(remaining)])
		}
		w.overflow()
	} else {
		_, _ = w.buf.Write(p)
	}
	return n, nil
}

func (b *PopplerBackend) run(ctx context.Context, tool string, args []string, output string, maxBytes int64) ([]byte, []byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	path, ok := b.tools[tool]
	if !ok {
		return nil, nil, pdfFailure(Unavailable, "PDF tool unavailable")
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		if err == nil {
			err = errors.New("not a regular file")
		}
		return nil, nil, Fail(Unavailable, "PDF tool unavailable", fmt.Errorf("stat Poppler tool %q: %w", path, err))
	}
	timeout := b.callTimeout
	if timeout <= 0 || timeout > 30*time.Second {
		timeout = 30 * time.Second
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	limit := b.outputLimit
	if limit <= 0 || limit > popplerOutputLimit {
		limit = popplerOutputLimit
	}
	overflow := make(chan struct{})
	var once sync.Once
	exceeded := func() { once.Do(func() { close(overflow) }) }
	stdout := &boundedPDFOutput{limit: limit, overflow: exceeded}
	stderr := &boundedPDFOutput{limit: limit, overflow: exceeded}
	cmd := b.command(path, args...)
	cmd.Dir = b.exeDir
	cmd.Env = pdfLocale(cmd.Env)
	cmd.Stdin = nil
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	preparePDFProcess(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, Fail(Unavailable, "PDF tool launch failed", pdfProcessDiagnostic(tool, "launch", err))
	}
	terminate, err := ownPDFProcess(cmd)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, nil, Fail(Unavailable, "PDF process isolation failed", pdfProcessDiagnostic(tool, "isolation", err))
	}
	defer terminate()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	outputTooLarge := func() bool {
		if output == "" {
			return false
		}
		st, e := os.Lstat(output)
		return e == nil && (!st.Mode().IsRegular() || st.Size() > maxBytes)
	}
	abort := func(failure error) ([]byte, []byte, error) {
		terminate()
		_ = cmd.Process.Kill()
		<-done
		return nil, nil, failure
	}
	for {
		select {
		case <-overflow:
			return abort(pdfFailure(TooLarge, "PDF tool output exceeds limit"))
		case <-callCtx.Done():
			return abort(callCtx.Err())
		case <-ticker.C:
			if outputTooLarge() {
				return abort(pdfFailure(TooLarge, "Rendered PDF page exceeds limit"))
			}
		case err = <-done:
			select {
			case <-overflow:
				return nil, nil, pdfFailure(TooLarge, "PDF tool output exceeds limit")
			default:
			}
			if e := callCtx.Err(); e != nil {
				return nil, nil, e
			}
			if outputTooLarge() {
				return nil, nil, pdfFailure(TooLarge, "Rendered PDF page exceeds limit")
			}
			if err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					cause := fmt.Errorf("Poppler %s exit status %d", tool, exit.ExitCode())
					switch exit.ExitCode() {
					case 1, 2, 3, 99:
						return nil, nil, Fail(Unprocessable, "PDF input cannot be processed", cause)
					}
					return nil, nil, Fail(Unavailable, "PDF tool execution failed", cause)
				}
				return nil, nil, Fail(Unavailable, "PDF tool execution failed", pdfProcessDiagnostic(tool, "wait", err))
			}
			if err := pdfNativeDiagnostic(tool, stderr.buf.Bytes()); err != nil {
				return nil, nil, err
			}
			return stdout.buf.Bytes(), stderr.buf.Bytes(), nil
		}
	}
}

// Poppler sometimes reports fatal parse failures while returning exit zero.
// Keep only the diagnostic category, never a PDF-derived message or excerpt.
func pdfNativeDiagnostic(tool string, stderr []byte) error {
	for line := range bytes.Lines(stderr) {
		line = bytes.TrimSpace(line)
		for _, category := range []struct {
			prefix string
			kind   Kind
		}{{"Syntax Error", Unprocessable}, {"I/O Error", Unprocessable}, {"Permission Error", Unprocessable}, {"Command Line Error", Unprocessable}, {"Config Error", Unavailable}, {"Internal Error", Unavailable}} {
			if bytes.HasPrefix(line, []byte(category.prefix+":")) || bytes.HasPrefix(line, []byte(category.prefix+" (")) {
				message := "PDF input cannot be processed"
				if category.kind == Unavailable {
					message = "PDF tool execution failed"
				}
				return Fail(category.kind, message, fmt.Errorf("Poppler %s reported %s", tool, category.prefix))
			}
		}
	}
	return nil
}

// Do not retain ExitError.Stderr, argv, or PDF paths in diagnostic causes.
func pdfProcessDiagnostic(tool, stage string, err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	var execErr *exec.Error
	if errors.As(err, &execErr) {
		err = execErr.Err
	}
	return fmt.Errorf("Poppler %s %s: %w", tool, stage, err)
}

func pdfLocale(env []string) []string {
	if env == nil {
		env = os.Environ()
	}
	out := make([]string, 0, len(env)+2)
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		if !strings.EqualFold(key, "LC_ALL") && !strings.EqualFold(key, "LANG") {
			out = append(out, item)
		}
	}
	return append(out, "LC_ALL=C", "LANG=C")
}

func privatePDFInput(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil || filepath.Base(absolute) != "input.pdf" {
		return "", pdfFailure(Unprocessable, "Invalid private PDF input")
	}
	st, err := os.Lstat(absolute)
	if err != nil || !st.Mode().IsRegular() {
		return "", pdfFailure(Unprocessable, "Invalid private PDF input")
	}
	return absolute, nil
}

func (b *PopplerBackend) Inspect(ctx context.Context, path string, maxPages int) (PDFInfo, error) {
	var result PDFInfo
	path, err := privatePDFInput(path)
	if err != nil {
		return result, err
	}
	if maxPages < 1 {
		return result, pdfFailure(Unprocessable, "Invalid PDF page limit")
	}
	summary, _, err := b.run(ctx, "pdfinfo", []string{path}, "", 0)
	if err != nil {
		return result, err
	}
	count, err := parsePDFSummary(string(summary), maxPages)
	if err != nil {
		return result, err
	}
	details, _, err := b.run(ctx, "pdfinfo", []string{"-f", "1", "-l", strconv.Itoa(count), "-box", path}, "", 0)
	if err != nil {
		return result, err
	}
	result.Pages, err = parsePDFPages(string(details), count)
	if err != nil {
		return PDFInfo{}, err
	}
	listing, _, err := b.run(ctx, "pdfimages", []string{"-list", path}, "", 0)
	if err != nil {
		return PDFInfo{}, err
	}
	if err = parsePDFImages(string(listing), result.Pages); err != nil {
		return PDFInfo{}, err
	}
	return result, nil
}

func parsePDFSummary(output string, maxPages int) (int, error) {
	count := 0
	encrypted := ""
	seenPages, seenEncrypted := false, false
	for line := range strings.Lines(output) {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "Pages":
			if seenPages {
				return 0, pdfFailure(Unprocessable, "Invalid PDF metadata")
			}
			seenPages = true
			var err error
			count, err = strconv.Atoi(value)
			if err != nil || count < 1 {
				return 0, pdfFailure(Unprocessable, "Invalid PDF metadata")
			}
		case "Encrypted":
			if seenEncrypted {
				return 0, pdfFailure(Unprocessable, "Invalid PDF metadata")
			}
			seenEncrypted = true
			fields := strings.Fields(value)
			if len(fields) > 0 {
				encrypted = fields[0]
			}
		}
	}
	if encrypted == "yes" {
		return 0, pdfFailure(Unprocessable, "Encrypted PDFs are not supported")
	}
	if !seenPages || encrypted != "no" {
		return 0, pdfFailure(Unprocessable, "Invalid PDF metadata")
	}
	if count > maxPages {
		return 0, pdfFailure(TooLarge, "PDF page count exceeds limit")
	}
	return count, nil
}

var pdfPageLine = regexp.MustCompile(`^Page\s+(?:(\d+)\s+)?(size|rot|CropBox):\s*(.*?)\s*$`)

func parsePDFPages(output string, count int) ([]PDFPageInfo, error) {
	pages := make([]PDFPageInfo, count)
	seen := make([][3]bool, count)
	cropSizes := make([][2]float64, count)
	invalid := func() ([]PDFPageInfo, error) { return nil, pdfFailure(Unprocessable, "Invalid PDF page metadata") }
	for i := range pages {
		pages[i].Page = i + 1
	}
	for line := range strings.Lines(output) {
		match := pdfPageLine.FindStringSubmatch(strings.TrimSpace(line))
		if match == nil {
			continue
		}
		page := 1
		if match[1] != "" {
			var err error
			page, err = strconv.Atoi(match[1])
			if err != nil {
				return invalid()
			}
		} else if count != 1 {
			return invalid()
		}
		if page < 1 || page > count {
			return invalid()
		}
		index := 0
		switch match[2] {
		case "rot":
			index = 1
		case "CropBox":
			index = 2
		}
		if seen[page-1][index] {
			return invalid()
		}
		seen[page-1][index] = true
		fields := strings.Fields(match[3])
		switch match[2] {
		case "size":
			if len(fields) < 4 || fields[1] != "x" || fields[3] != "pts" {
				return invalid()
			}
			width, ok := positivePDFFloat(fields[0])
			if !ok {
				return invalid()
			}
			height, ok := positivePDFFloat(fields[2])
			if !ok {
				return invalid()
			}
			pages[page-1].WidthPoints = width
			pages[page-1].HeightPoints = height
		case "rot":
			if len(fields) != 1 {
				return invalid()
			}
			rotation, err := strconv.Atoi(fields[0])
			if err != nil || (rotation != 0 && rotation != 90 && rotation != 180 && rotation != 270) {
				return invalid()
			}
			pages[page-1].Rotation = rotation
		case "CropBox":
			if len(fields) != 4 {
				return invalid()
			}
			var coords [4]float64
			for i, f := range fields {
				v, err := strconv.ParseFloat(f, 64)
				if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
					return invalid()
				}
				coords[i] = v
			}
			w, h := coords[2]-coords[0], coords[3]-coords[1]
			if w < 0 || h < 0 || math.IsInf(w, 0) || math.IsInf(h, 0) {
				return invalid()
			}
			cropSizes[page-1] = [2]float64{w, h}
		}
	}
	for i, flags := range seen {
		if !flags[0] || !flags[1] || !flags[2] {
			return invalid()
		}
		// CropBox coordinates are printed to two decimals. The crop-derived
		// "size" line has higher precision, including for sub-point pages.
		for j, size := range []float64{pages[i].WidthPoints, pages[i].HeightPoints} {
			if math.Abs(cropSizes[i][j]-size) > .02+size*1e-5 {
				return invalid()
			}
		}
	}
	return pages, nil
}

func positivePDFFloat(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && v > 0 && !math.IsNaN(v) && !math.IsInf(v, 0)
}

func parsePDFImages(output string, pages []PDFPageInfo) error {
	header, separator := false, false
	seen := make(map[int]bool)
	last := -1
	invalid := func() error { return pdfFailure(Unprocessable, "Invalid PDF image metadata") }
	for line := range strings.Lines(output) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.Join(fields, " ") == "page num type width height color comp bpc enc interp object ID x-ppi y-ppi size ratio" {
			if header {
				return invalid()
			}
			header = true
			continue
		}
		if strings.Trim(strings.TrimSpace(line), "-") == "" {
			if !header || separator {
				return invalid()
			}
			separator = true
			continue
		}
		inline := len(fields) == 15 && fields[10] == "[inline]"
		if !header || !separator || (len(fields) != 16 && !inline) {
			return invalid()
		}
		page, e1 := strconv.Atoi(fields[0])
		number, e2 := strconv.Atoi(fields[1])
		width, e3 := strconv.Atoi(fields[3])
		height, e4 := strconv.Atoi(fields[4])
		if e1 != nil || e2 != nil || e3 != nil || e4 != nil || page < 1 || page > len(pages) || number < 0 || seen[number] || number <= last || width < 1 || height < 1 {
			return invalid()
		}
		switch fields[2] {
		case "image", "mask", "smask", "stencil":
		default:
			return invalid()
		}
		seen[number] = true
		last = number
		pages[page-1].HasRaster = true
	}
	if !header || !separator {
		return invalid()
	}
	return nil
}

func (b *PopplerBackend) ExtractText(ctx context.Context, path string, page int) (string, error) {
	path, err := privatePDFInput(path)
	if err != nil {
		return "", err
	}
	if page < 1 {
		return "", pdfFailure(Unprocessable, "Invalid PDF page")
	}
	n := strconv.Itoa(page)
	out, _, err := b.run(ctx, "pdftotext", []string{"-f", n, "-l", n, "-raw", "-enc", "UTF-8", "-eol", "unix", path, "-"}, "", 0)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(out) {
		body := bytes.TrimSuffix(bytes.TrimSuffix(out, []byte("\f")), []byte("\n"))
		lines := 0
		if len(body) > 0 {
			lines = bytes.Count(body, []byte("\n")) + 1
		}
		return "", Fail(Unprocessable, "Invalid PDF text encoding", &pdfTextEncodingError{size: int64(len(out)), lines: lines})
	}
	return strings.TrimSuffix(string(out), "\f"), nil
}

// RenderPage supplies one bounded raster for blank validation or OCR.
func (b *PopplerBackend) RenderPage(ctx context.Context, path string, page, dpi int, outputPath string, maxBytes int64) (err error) {
	path, err = privatePDFInput(path)
	if err != nil {
		return err
	}
	outputPath, err = filepath.Abs(outputPath)
	if err != nil || page < 1 || dpi < 1 || filepath.Dir(outputPath) != filepath.Dir(path) || filepath.Base(outputPath) != "blank-"+strconv.Itoa(page)+".png" {
		return pdfFailure(Unprocessable, "Invalid private PDF render output")
	}
	if maxBytes <= 0 {
		return pdfFailure(TooLarge, "Rendered PDF page exceeds limit")
	}
	if maxBytes > popplerRenderLimit {
		maxBytes = popplerRenderLimit
	}
	if _, e := os.Lstat(outputPath); !os.IsNotExist(e) {
		return pdfFailure(Unprocessable, "PDF render output already exists")
	}
	defer func() {
		if err != nil {
			_ = os.Remove(outputPath)
		}
	}()
	n := strconv.Itoa(page)
	_, _, err = b.run(ctx, "pdftoppm", []string{"-singlefile", "-f", n, "-l", n, "-r", strconv.Itoa(dpi), "-cropbox", "-png", path, strings.TrimSuffix(outputPath, ".png")}, outputPath, maxBytes)
	if err != nil {
		return err
	}
	st, e := os.Lstat(outputPath)
	if e != nil || !st.Mode().IsRegular() || st.Size() < 1 {
		return pdfFailure(Unprocessable, "Invalid rendered PDF page")
	}
	if st.Size() > maxBytes {
		return pdfFailure(TooLarge, "Rendered PDF page exceeds limit")
	}
	return nil
}
