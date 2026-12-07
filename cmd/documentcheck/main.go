// documentcheck orchestrates synthetic OCR qualification and replays captured
// Python tensors through the deployment's native ONNX Runtime. It is not an OCR API.
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"html"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	ort "github.com/yalue/onnxruntime_go"
	"golang.org/x/text/unicode/norm"
)

const (
	maxTensorElements int64 = 32 * 1024 * 1024 // 128 MiB per float32 tensor.
	maxJSONBytes      int64 = 32 * 1024 * 1024
	maxModelBytes     int64 = 1024 * 1024 * 1024
)

type options struct {
	Manifest, Config, Python, ORT, Report string
}

type resource struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type probe struct {
	ID           string  `json:"id"`
	ModelPath    string  `json:"model_path"`
	InputPath    string  `json:"input_path"`
	ExpectedPath string  `json:"expected_path"`
	InputName    string  `json:"input_name"`
	OutputName   string  `json:"output_name"`
	InputShape   []int64 `json:"input_shape"`
	OutputShape  []int64 `json:"output_shape"`
	ATol         float64 `json:"atol"`
	RTol         float64 `json:"rtol"`
}

type probeReplay struct {
	ID         string  `json:"id"`
	Shape      []int64 `json:"shape"`
	ElapsedMS  float64 `json:"elapsed_ms"`
	MaxAbsDiff float64 `json:"max_abs_diff"`
	Passed     bool    `json:"passed"`
	Error      string  `json:"error,omitempty"`
}

type nativeReplay struct {
	Passed         bool          `json:"passed"`
	RuntimeVersion string        `json:"runtime_version"`
	DLLSHA256      string        `json:"dll_sha256"`
	DLLPath        string        `json:"dll_path"`
	Probes         []probeReplay `json:"probes"`
	Error          string        `json:"error,omitempty"`
}

type pageResult struct {
	Page           int          `json:"page"`
	Method         string       `json:"method"`
	Expected       string       `json:"expected"`
	Text           string       `json:"text"`
	CER            float64      `json:"cer"`
	Edits          int          `json:"edits"`
	ReferenceChars int          `json:"reference_chars"`
	OrderPassed    bool         `json:"order_passed"`
	MethodPassed   bool         `json:"method_passed"`
	Passed         bool         `json:"passed"`
	Lines          []lineResult `json:"lines"`
}

type lineResult struct {
	Text string `json:"text"`
}

type manifestPage struct {
	Text   string   `json:"text"`
	Lines  []string `json:"lines"`
	Method string   `json:"method"`
}

type manifestCase struct {
	ID          string         `json:"id"`
	Path        string         `json:"path"`
	Kind        string         `json:"kind"`
	Category    string         `json:"category"`
	ExpectError string         `json:"expect_error"`
	Pages       []manifestPage `json:"pages"`
}

type caseResult struct {
	ID            string          `json:"id"`
	Path          string          `json:"path"`
	Kind          string          `json:"kind"`
	Category      string          `json:"category"`
	Passed        bool            `json:"passed"`
	ElapsedMS     float64         `json:"elapsed_ms"`
	Pages         []pageResult    `json:"pages"`
	Error         json.RawMessage `json:"error,omitempty"`
	ExpectedError json.RawMessage `json:"expected_error,omitempty"`
}

type summary struct {
	QualityPassed    bool            `json:"quality_passed"`
	TotalCharacters  int64           `json:"total_characters"`
	TotalEdits       int64           `json:"total_edits"`
	CER              float64         `json:"cer"`
	MaxPageCER       float64         `json:"max_page_cer"`
	OrderPassed      bool            `json:"order_passed"`
	FaultCasesPassed bool            `json:"fault_cases_passed"`
	ImageCases       int             `json:"image_cases"`
	PDFCases         int             `json:"pdf_cases"`
	ElapsedMS        float64         `json:"elapsed_ms"`
	Memory           json.RawMessage `json:"memory"`
}

type pythonResult struct {
	Succeeded bool   `json:"succeeded"`
	Passed    bool   `json:"passed"`
	Error     string `json:"error,omitempty"`
}

type qualification struct {
	SchemaVersion  int                 `json:"schema_version"`
	ManifestSHA256 string              `json:"manifest_sha256"`
	Passed         bool                `json:"passed"`
	CreatedUTC     string              `json:"created_utc"`
	Environment    json.RawMessage     `json:"environment"`
	Resources      map[string]resource `json:"resources"`
	OCRConfig      json.RawMessage     `json:"ocr_config"`
	PDFBackend     json.RawMessage     `json:"pdf_backend"`
	Cases          []caseResult        `json:"cases"`
	Summary        summary             `json:"summary"`
	Probes         []probe             `json:"probes"`
	Failures       []string            `json:"failures"`
	NativeReplay   nativeReplay        `json:"native_replay"`
	PythonRunner   pythonResult        `json:"python_runner"`
	document       map[string]json.RawMessage
}

func main() {
	dll, err := filepath.Abs("onnxruntime.dll")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	opts := options{}
	flag.StringVar(&opts.Manifest, "manifest", "testdata/document/manifest.json", "synthetic fixture manifest")
	flag.StringVar(&opts.Report, "report", "docs/deeptutor-ocr-qualification.md", "Markdown report (JSON is written alongside)")
	flag.StringVar(&opts.Config, "config", "scripts/documentcheck/resources.json", "frozen resource configuration")
	flag.StringVar(&opts.Python, "python", envDefault("OCR_CHECK_PYTHON", "python"), "Python executable")
	flag.StringVar(&opts.ORT, "ort", envDefault("ORT_LIB_PATH", dll), "deployment ONNX Runtime shared library")
	flag.Parse()
	if flag.NArg() != 0 {
		fmt.Fprintln(os.Stderr, "unexpected positional arguments")
		os.Exit(2)
	}
	launch := func(python string, args, env []string) error {
		cmd := exec.Command(python, args...)
		cmd.Env, cmd.Stdout, cmd.Stderr = env, os.Stdout, os.Stderr
		return cmd.Run()
	}
	os.Exit(run(opts, launch, replayNative, os.Stderr))
}

func envDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

type runnerFunc func(string, []string, []string) error
type replayFunc func(*qualification, string, string) nativeReplay

func run(opts options, launch runnerFunc, replay replayFunc, log io.Writer) int {
	output := strings.TrimSuffix(opts.Report, ".md") + ".json"
	if filepath.Clean(output) == filepath.Clean(opts.Report) {
		fmt.Fprintln(log, "Markdown report and JSON output must have different paths")
		return 1
	}
	if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
		fmt.Fprintln(log, err)
		return 1
	}
	// A failed launch must never reuse a previous successful qualification.
	if err := os.Remove(output); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(log, "remove stale JSON: %v\n", err)
		return 1
	}
	args := []string{"-u", "scripts/documentcheck/qualify.py", "--manifest", opts.Manifest,
		"--config", opts.Config, "--output", output, "--probe-dir", ".cache/documentcheck/probes"}
	runnerErr := launch(opts.Python, args, pythonEnv(os.Environ()))
	q := qualification{SchemaVersion: 1, CreatedUTC: time.Now().UTC().Format(time.RFC3339), Failures: []string{}}
	data, readErr := readBounded(output, maxJSONBytes)
	if readErr == nil {
		var parsed qualification
		readErr = json.Unmarshal(data, &parsed)
		if readErr == nil {
			readErr = json.Unmarshal(data, &parsed.document)
			if parsed.document == nil {
				readErr = errors.New("runner JSON must be an object")
			}
		}
		if readErr == nil {
			q = parsed
		}
	}
	pythonPassed := q.Passed
	q.PythonRunner = pythonResult{Succeeded: runnerErr == nil, Passed: pythonPassed}
	if runnerErr != nil {
		q.PythonRunner.Error = runnerErr.Error()
		q.Failures = append(q.Failures, "Python runner failed: "+runnerErr.Error())
	}
	if readErr != nil {
		q.Failures = append(q.Failures, "fresh Python report unavailable or invalid: "+readErr.Error())
		q.NativeReplay = nativeReplay{Probes: []probeReplay{}, Error: "no valid fresh Python report; native replay cannot run"}
	} else {
		q.Failures = append(q.Failures, qualityFailures(&q, opts.Manifest)...)
		q.NativeReplay = replay(&q, opts.ORT, opts.Config)
	}
	if !pythonPassed {
		q.Failures = append(q.Failures, "Python qualification passed=false")
	}
	if !q.NativeReplay.Passed {
		message := q.NativeReplay.Error
		if message == "" {
			message = "native replay passed=false"
		}
		q.Failures = append(q.Failures, "Go native replay failed: "+message)
	}
	q.Passed = runnerErr == nil && readErr == nil && pythonPassed && q.NativeReplay.Passed && len(q.Failures) == 0
	if err := writeReports(opts.Report, output, &q); err != nil {
		fmt.Fprintf(log, "write qualification reports: %v\n", err)
		return 1
	}
	fmt.Fprintf(log, "qualification passed=%v; reports: %s, %s\n", q.Passed, opts.Report, output)
	if !q.Passed {
		for _, failure := range q.Failures {
			fmt.Fprintln(log, failure)
		}
		return 1
	}
	return 0
}

func pythonEnv(base []string) []string {
	env := make([]string, 0, len(base)+2)
	for _, item := range base {
		key, _, _ := strings.Cut(item, "=")
		if !strings.EqualFold(key, "PYTHONUTF8") && !strings.EqualFold(key, "PYTHONIOENCODING") {
			env = append(env, item)
		}
	}
	return append(env, "PYTHONUTF8=1", "PYTHONIOENCODING=utf-8")
}

func qualityFailures(q *qualification, manifestPath string) []string {
	return append(reportedQualityFailures(q), manifestFailures(q, manifestPath)...)
}

func reportedQualityFailures(q *qualification) []string {
	var failures []string
	if q.SchemaVersion != 1 {
		failures = append(failures, fmt.Sprintf("unsupported Python report schema_version=%d", q.SchemaVersion))
	}
	s := q.Summary
	if !s.QualityPassed || !finite(s.CER) || s.CER < 0 || s.CER > .05 || !finite(s.MaxPageCER) || s.MaxPageCER < 0 || s.MaxPageCER > .10 {
		failures = append(failures, "quality gate failed: overall CER must be <=5% and each page <=10%")
	}
	if !s.OrderPassed {
		failures = append(failures, "reading-order gate failed")
	}
	if !s.FaultCasesPassed {
		failures = append(failures, "fault-case gate failed")
	}
	for _, c := range q.Cases {
		if !c.Passed {
			failures = append(failures, fmt.Sprintf("case %s failed: %s", c.ID, jsonText(c.Error)))
		}
		for _, p := range c.Pages {
			if !p.Passed || !p.OrderPassed || !finite(p.CER) || p.CER < 0 || p.CER > .10 {
				failures = append(failures, fmt.Sprintf("case %s page %d failed quality/order gate", c.ID, p.Page))
			}
		}
	}
	return failures
}

func finite(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }

// Scoring is independent of Python's supplied metrics. Bounds also prevent a
// malformed report from turning quadratic edit-distance work into unbounded CPU.
const maxScoreRunes = 8192
const maxScoreCells int64 = 16 * 1024 * 1024

func normalizedText(text string) []rune {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	return []rune(strings.ReplaceAll(norm.NFC.String(text), "\n", ""))
}

func textDistance(a, b []rune) (int, error) {
	if len(a) > maxScoreRunes || len(b) > maxScoreRunes || int64(len(a))*int64(len(b)) > maxScoreCells {
		return 0, errors.New("qualification text exceeds scoring work limit")
	}
	if len(a) < len(b) {
		a, b = b, a
	}
	previous, current := make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i, char := range a {
		current[0] = i + 1
		for j, other := range b {
			cost := 0
			if char != other {
				cost = 1
			}
			current[j+1] = min(current[j]+1, previous[j+1]+1, previous[j]+cost)
		}
		previous, current = current, previous
	}
	return previous[len(b)], nil
}

func lineOrder(expected []string, actual []lineResult) (bool, error) {
	if len(expected) != len(actual) {
		return false, nil
	}
	if len(expected) > 128 {
		return false, errors.New("qualification line count exceeds 128")
	}
	wanted, found := make([][]rune, len(expected)), make([][]rune, len(actual))
	var left, right int64
	for i := range expected {
		wanted[i], found[i] = normalizedText(expected[i]), normalizedText(actual[i].Text)
		left += int64(len(wanted[i]))
		right += int64(len(found[i]))
	}
	if left*right > maxScoreCells {
		return false, errors.New("line-order comparison exceeds scoring work limit")
	}
	for i, line := range wanted {
		bestIndex, bestDistance := -1, int(^uint(0)>>1)
		for j, candidate := range found {
			d, err := textDistance(line, candidate)
			if err != nil {
				return false, err
			}
			// Strict less-than retains Python min()'s first-index tie breaking.
			if d < bestDistance {
				bestIndex, bestDistance = j, d
			}
		}
		if bestIndex != i {
			return false, nil
		}
	}
	return true, nil
}

func manifestFailures(q *qualification, path string) []string {
	data, err := readBounded(path, maxJSONBytes)
	if err != nil {
		return []string{fmt.Sprintf("read qualification manifest: %v", err)}
	}
	hash := sha256.Sum256(data)
	if !strings.EqualFold(q.ManifestSHA256, hex.EncodeToString(hash[:])) {
		return []string{"Python manifest_sha256 differs from specified --manifest"}
	}
	var manifest struct {
		SchemaVersion int            `json:"schema_version"`
		Cases         []manifestCase `json:"cases"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return []string{fmt.Sprintf("decode manifest: %v", err)}
	}
	if manifest.SchemaVersion != 1 || len(manifest.Cases) == 0 || len(manifest.Cases) > 256 {
		return []string{"manifest requires schema_version=1 and 1..256 cases"}
	}
	var failures []string
	fail := func(format string, args ...any) { failures = append(failures, fmt.Sprintf(format, args...)) }
	if len(q.Cases) != len(manifest.Cases) {
		fail("manifest case coverage: got %d cases, require %d", len(q.Cases), len(manifest.Cases))
	}
	seen, reported := map[string]bool{}, map[string]bool{}
	for _, c := range q.Cases {
		if reported[c.ID] {
			fail("duplicate reported case %q", c.ID)
		}
		reported[c.ID] = true
	}
	var characters, edits int64
	var maxCER float64
	images, pdfs, pageCount := 0, 0, 0
	allPages, allOrder, allFaults := true, true, true
	for index, expected := range manifest.Cases {
		if expected.ID == "" || seen[expected.ID] || !filepath.IsLocal(expected.Path) || (expected.Kind != "image" && expected.Kind != "pdf") {
			fail("invalid/duplicate manifest identity at case %d", index+1)
		}
		seen[expected.ID] = true
		if expected.Kind == "image" {
			images++
		} else if expected.Kind == "pdf" {
			pdfs++
		}
		if index >= len(q.Cases) {
			fail("missing manifest case %s", expected.ID)
			continue
		}
		actual := q.Cases[index]
		if actual.ID != expected.ID || actual.Path != expected.Path || actual.Kind != expected.Kind || actual.Category != expected.Category {
			fail("case %d identity/path/kind/category differs from manifest %s", index+1, expected.ID)
		}
		var expectedError string
		if err := json.Unmarshal(actual.ExpectedError, &expectedError); err != nil || expectedError != expected.ExpectError {
			fail("case %s expected_error differs from manifest", expected.ID)
		}
		if len(actual.Pages) != len(expected.Pages) {
			fail("case %s page coverage: got %d, require %d", expected.ID, len(actual.Pages), len(expected.Pages))
		}
		if expected.ExpectError != "" {
			var fault struct {
				Code   string `json:"code"`
				Detail string `json:"detail"`
			}
			valid := (expected.ExpectError == "encrypted" || expected.ExpectError == "corrupt") && len(expected.Pages) == 0 && len(actual.Pages) == 0
			valid = valid && json.Unmarshal(actual.Error, &fault) == nil && fault.Code == expected.ExpectError && fault.Detail != ""
			if !valid || actual.Passed != valid {
				fail("case %s expected fault was not independently confirmed", expected.ID)
			}
			allFaults = allFaults && valid
			continue
		}
		casePassed := jsonText(actual.Error) == ""
		if !casePassed {
			fail("case %s has unexpected error: %s", expected.ID, jsonText(actual.Error))
		}
		if len(expected.Pages) == 0 || len(expected.Pages) > 20 || (expected.Kind == "image" && len(expected.Pages) != 1) {
			fail("case %s invalid manifest page count", expected.ID)
			continue
		}
		casePassed = casePassed && len(actual.Pages) == len(expected.Pages)
		for pageIndex, wanted := range expected.Pages {
			pageCount++
			if wanted.Text != strings.Join(wanted.Lines, "\n") || (wanted.Method != "ocr" && wanted.Method != "text_layer") {
				fail("case %s page %d invalid manifest text/lines/method", expected.ID, pageIndex+1)
			}
			var page pageResult
			if pageIndex < len(actual.Pages) {
				page = actual.Pages[pageIndex]
			}
			reference, observed := normalizedText(wanted.Text), normalizedText(page.Text)
			distance, err := textDistance(reference, observed)
			if err != nil {
				fail("case %s page %d: %v", expected.ID, pageIndex+1, err)
				allPages = false
				continue
			}
			cer := float64(0)
			if len(reference) > 0 {
				cer = float64(distance) / float64(len(reference))
			} else if len(observed) > 0 {
				cer = 1
			}
			characters += int64(len(reference))
			edits += int64(distance)
			maxCER = math.Max(maxCER, cer)
			order, err := lineOrder(wanted.Lines, page.Lines)
			if err != nil {
				fail("case %s page %d: %v", expected.ID, pageIndex+1, err)
			}
			allOrder = allOrder && order && err == nil
			method := page.Method == wanted.Method
			passed := cer <= .10 && order && err == nil && method && page.Page == pageIndex+1
			allPages, casePassed = allPages && passed, casePassed && passed
			texts := make([]string, len(page.Lines))
			for i, line := range page.Lines {
				texts[i] = line.Text
			}
			if page.Expected != wanted.Text || !slices.Equal(observed, normalizedText(strings.Join(texts, "\n"))) {
				fail("case %s page %d expected/actual text disagrees with manifest or lines", expected.ID, pageIndex+1)
			}
			if page.ReferenceChars != len(reference) || page.Edits != distance || !sameMetric(page.CER, cer) || page.OrderPassed != order || page.MethodPassed != method || page.Passed != passed || !passed {
				fail("case %s page %d recomputed CER/counts/method/order/passed disagree or failed", expected.ID, pageIndex+1)
			}
		}
		if actual.Passed != casePassed || !casePassed {
			fail("case %s recomputed passed gate failed or disagrees", expected.ID)
		}
	}
	cer := 1.0
	if characters > 0 {
		cer = float64(edits) / float64(characters)
	}
	if pageCount == 0 {
		maxCER, allOrder = 1, false
	}
	quality := cer <= .05 && pageCount > 0 && allPages
	s := q.Summary
	if s.TotalCharacters != characters || s.TotalEdits != edits || !sameMetric(s.CER, cer) || !sameMetric(s.MaxPageCER, maxCER) || s.ImageCases != images || s.PDFCases != pdfs {
		fail("summary counts/CER disagree with manifest recomputation: characters=%d edits=%d CER=%g max_page_CER=%g images=%d pdfs=%d", characters, edits, cer, maxCER, images, pdfs)
	}
	if s.QualityPassed != quality || s.OrderPassed != allOrder || s.FaultCasesPassed != allFaults || !quality || !allOrder || !allFaults {
		fail("summary quality/order/fault flags disagree with independent gates or failed")
	}
	return failures
}

func sameMetric(actual, expected float64) bool {
	return finite(actual) && actual >= 0 && math.Abs(actual-expected) <= 1e-12
}

func shapeElements(shape []int64) (int64, error) {
	if len(shape) == 0 || len(shape) > 8 {
		return 0, fmt.Errorf("invalid tensor rank %d (allowed 1..8)", len(shape))
	}
	n := int64(1)
	for _, dimension := range shape {
		if dimension <= 0 || dimension > maxTensorElements/n {
			return 0, fmt.Errorf("invalid or oversized tensor shape %v", shape)
		}
		n *= dimension
	}
	return n, nil
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, fmt.Errorf("%s is not a regular file within %d bytes", path, limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", path, limit)
	}
	return data, nil
}

func readTensor(path string, shape []int64) ([]float32, error) {
	n, err := shapeElements(shape)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(path) {
		return nil, fmt.Errorf("tensor path must be absolute: %s", path)
	}
	data, err := readBounded(path, n*4)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != n*4 {
		return nil, fmt.Errorf("tensor byte length %d, expected %d for %v", len(data), n*4, shape)
	}
	values := make([]float32, int(n))
	for i := range values {
		values[i] = math.Float32frombits(binary.LittleEndian.Uint32(data[i*4:]))
		if !finite(float64(values[i])) {
			return nil, fmt.Errorf("non-finite tensor value at index %d", i)
		}
	}
	return values, nil
}

func validateTolerance(atol, rtol float64) error {
	if !finite(atol) || !finite(rtol) || atol < 0 || rtol < 0 || atol > .001 || rtol > .001 {
		return fmt.Errorf("invalid tolerances atol=%g rtol=%g (each must be finite and within [0, 0.001])", atol, rtol)
	}
	return nil
}

func compareFloats(actual, expected []float32, atol, rtol float64) (float64, error) {
	if err := validateTolerance(atol, rtol); err != nil {
		return 0, err
	}
	if len(actual) == 0 || len(actual) != len(expected) {
		return 0, fmt.Errorf("tensor data lengths differ or are empty: %d vs %d", len(actual), len(expected))
	}
	var maxDiff float64
	firstMismatch := -1
	for i, want := range expected {
		a, b := float64(actual[i]), float64(want)
		if !finite(a) || !finite(b) {
			return maxDiff, fmt.Errorf("non-finite comparison value at index %d", i)
		}
		diff := math.Abs(a - b)
		maxDiff = math.Max(maxDiff, diff)
		if diff > atol+rtol*math.Abs(b) && firstMismatch < 0 {
			firstMismatch = i
		}
	}
	if firstMismatch >= 0 {
		return maxDiff, fmt.Errorf("numeric mismatch at index %d: Go=%g Python=%g (atol=%g rtol=%g)", firstMismatch, actual[firstMismatch], expected[firstMismatch], atol, rtol)
	}
	return maxDiff, nil
}

func compareTensor(shape []int64, data []float32, expectedShape []int64, expected []float32, atol, rtol float64) (float64, error) {
	n, err := shapeElements(shape)
	if err != nil {
		return 0, err
	}
	if !slices.Equal(shape, expectedShape) {
		return 0, fmt.Errorf("output shape mismatch: Go=%v Python=%v", shape, expectedShape)
	}
	if int64(len(data)) != n || int64(len(expected)) != n {
		return 0, fmt.Errorf("output data length does not match shape %v: Go=%d Python=%d", shape, len(data), len(expected))
	}
	return compareFloats(data, expected, atol, rtol)
}

func validateProbes(probes []probe) error {
	if len(probes) != 2 {
		return fmt.Errorf("need exactly one det and one rec probe, got %d", len(probes))
	}
	seen := map[string]bool{}
	for _, p := range probes {
		if (p.ID != "det" && p.ID != "rec") || seen[p.ID] {
			return fmt.Errorf("unknown or duplicate probe %q", p.ID)
		}
		seen[p.ID] = true
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxModelBytes {
		return "", fmt.Errorf("invalid model/library file size or type: %s", path)
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxModelBytes+1))
	if err != nil {
		return "", err
	}
	if n > maxModelBytes {
		return "", fmt.Errorf("model/library exceeds size bound: %s", path)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readFrozenResources(path string) (map[string]resource, error) {
	data, err := readBounded(path, maxJSONBytes)
	if err != nil {
		return nil, fmt.Errorf("read frozen config: %w", err)
	}
	var config struct {
		SchemaVersion int                 `json:"schema_version"`
		Models        map[string]resource `json:"models"`
	}
	if err := json.Unmarshal(data, &config); err != nil {
		return nil, fmt.Errorf("decode frozen config: %w", err)
	}
	if config.SchemaVersion != 1 {
		return nil, fmt.Errorf("unsupported frozen config schema_version=%d", config.SchemaVersion)
	}
	for _, id := range []string{"det", "rec"} {
		r := config.Models[id]
		hash, err := hex.DecodeString(r.SHA256)
		if err != nil || len(hash) != sha256.Size || r.Path == "" {
			return nil, fmt.Errorf("frozen config %s missing valid path/SHA-256", id)
		}
	}
	return config.Models, nil
}

func verifyModel(p probe, resources, frozen map[string]resource) error {
	if !filepath.IsAbs(p.ModelPath) {
		return fmt.Errorf("%s model_path must be absolute", p.ID)
	}
	actual, err := fileSHA256(p.ModelPath)
	if err != nil {
		return err
	}
	for _, source := range []struct {
		name   string
		models map[string]resource
	}{{"Python resource", resources}, {"frozen config", frozen}} {
		r, ok := source.models[p.ID]
		decoded, err := hex.DecodeString(r.SHA256)
		if !ok || err != nil || len(decoded) != sha256.Size {
			return fmt.Errorf("%s has missing/invalid %s SHA-256", p.ID, source.name)
		}
		if !strings.EqualFold(actual, r.SHA256) {
			return fmt.Errorf("%s model SHA-256 mismatch against %s: Go=%s expected=%s", p.ID, source.name, actual, r.SHA256)
		}
	}
	return nil
}

func replayNative(q *qualification, dll, configPath string) (result nativeReplay) {
	result.Probes = []probeReplay{}
	fail := func(err error) nativeReplay { result.Passed = false; result.Error = err.Error(); return result }
	abs, err := filepath.Abs(dll)
	if err != nil {
		return fail(err)
	}
	result.DLLPath = abs
	result.DLLSHA256, err = fileSHA256(abs)
	if err != nil {
		return fail(fmt.Errorf("deployment runtime: %w", err))
	}
	if err := validateProbes(q.Probes); err != nil {
		return fail(err)
	}
	frozen, err := readFrozenResources(configPath)
	if err != nil {
		return fail(err)
	}
	ort.SetSharedLibraryPath(abs)
	if err := ort.InitializeEnvironment(); err != nil {
		return fail(err)
	}
	defer func() {
		if err := ort.DestroyEnvironment(); err != nil {
			result.Passed = false
			if result.Error != "" {
				result.Error += "\n"
			}
			result.Error += fmt.Sprintf("destroy ORT environment: %v", err)
		}
	}()
	result.RuntimeVersion = ort.GetVersion()
	var failures []error
	for _, p := range q.Probes {
		r, err := replayProbe(p, q.Resources, frozen)
		if err != nil {
			r.Error = err.Error()
			failures = append(failures, fmt.Errorf("%s: %w", p.ID, err))
		}
		result.Probes = append(result.Probes, r)
	}
	if err := errors.Join(failures...); err != nil {
		return fail(err)
	}
	result.Passed = true
	return result
}

func replayProbe(p probe, resources, frozen map[string]resource) (result probeReplay, err error) {
	result.ID = p.ID
	// Cleanup errors are qualification failures too. Defers run in reverse order:
	// allocated output, input, session, options; the caller finally frees the env.
	cleanup := func(label string, destroy func() error) {
		if e := destroy(); e != nil {
			err = errors.Join(err, fmt.Errorf("destroy %s: %w", label, e))
			result.Passed = false
		}
	}
	if err = verifyModel(p, resources, frozen); err != nil {
		return result, err
	}
	if p.InputName == "" || p.OutputName == "" || strings.ContainsRune(p.InputName+p.OutputName, '\x00') {
		return result, errors.New("missing or invalid tensor names")
	}
	if err = validateTolerance(p.ATol, p.RTol); err != nil {
		return result, err
	}
	input, err := readTensor(p.InputPath, p.InputShape)
	if err != nil {
		return result, fmt.Errorf("input: %w", err)
	}
	expected, err := readTensor(p.ExpectedPath, p.OutputShape)
	if err != nil {
		return result, fmt.Errorf("reference: %w", err)
	}
	opts, err := ort.NewSessionOptions()
	if err != nil {
		return result, err
	}
	defer cleanup("session options", opts.Destroy)
	if err = opts.SetIntraOpNumThreads(2); err != nil {
		return result, err
	}
	if err = opts.SetInterOpNumThreads(1); err != nil {
		return result, err
	}
	session, err := ort.NewDynamicAdvancedSession(p.ModelPath, []string{p.InputName}, []string{p.OutputName}, opts)
	if err != nil {
		return result, err
	}
	defer cleanup("session", session.Destroy)
	tensor, err := ort.NewTensor(ort.Shape(p.InputShape), input)
	if err != nil {
		return result, err
	}
	defer cleanup("input", tensor.Destroy)
	outputs := []ort.Value{nil}
	defer func() {
		for _, output := range outputs {
			if output != nil {
				cleanup("output", output.Destroy)
			}
		}
	}()
	start := time.Now()
	err = session.Run([]ort.Value{tensor}, outputs)
	result.ElapsedMS = float64(time.Since(start)) / float64(time.Millisecond)
	if err != nil {
		return result, err
	}
	output, ok := outputs[0].(*ort.Tensor[float32])
	if !ok {
		return result, fmt.Errorf("output is %T, expected *ort.Tensor[float32]", outputs[0])
	}
	result.Shape = append([]int64(nil), output.GetShape()...)
	result.MaxAbsDiff, err = compareTensor(result.Shape, output.GetData(), p.OutputShape, expected, p.ATol, p.RTol)
	result.Passed = err == nil
	return result, err
}

func writeReports(markdownPath, jsonPath string, q *qualification) error {
	// Keep runner-only fields (line boxes, backend metadata, model provenance)
	// byte-for-byte semantically intact instead of round-tripping a partial schema.
	document := q.document
	if document == nil {
		data, err := json.Marshal(q)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &document); err != nil {
			return err
		}
	}
	for key, value := range map[string]any{"passed": q.Passed, "failures": q.Failures, "native_replay": q.NativeReplay, "python_runner": q.PythonRunner} {
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		document[key] = data
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(jsonPath, append(data, '\n'), 0644); err != nil {
		return err
	}
	return os.WriteFile(markdownPath, []byte(renderMarkdown(q)), 0644)
}

func mdCell(value string) string {
	value = html.EscapeString(value)
	value = strings.ReplaceAll(value, "|", "\\|")
	value = strings.ReplaceAll(value, "\r", "")
	return strings.ReplaceAll(value, "\n", "<br>")
}

func jsonText(data json.RawMessage) string {
	if len(data) == 0 || bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return ""
	}
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		return text
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, data); err == nil {
		return compact.String()
	}
	return string(data)
}

func renderMarkdown(q *qualification) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# DeepTutor OCR Synthetic Qualification\n\n- Overall passed: **%v**\n- Created UTC: %s\n- Schema version: %d\n- Manifest SHA-256: %s\n- Python process succeeded: %v; Python qualification passed: %v\n- Go native replay passed: %v\n\n", q.Passed, q.CreatedUTC, q.SchemaVersion, mdCell(q.ManifestSHA256), q.PythonRunner.Succeeded, q.PythonRunner.Passed, q.NativeReplay.Passed)
	b.WriteString("This is synthetic qualification only. It does not implement or validate production Go OCR/PDF algorithms, an API, NAS deployment, or target-machine behavior. Native Go replay validates only captured real det/rec tensors against Python references on this machine.\n\n")
	b.WriteString("## Resource Hashes\n\n| Resource | Path | SHA-256 |\n| --- | --- | --- |\n")
	keys := make([]string, 0, len(q.Resources))
	for key := range q.Resources {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		r := q.Resources[key]
		fmt.Fprintf(&b, "| %s | %s | %s |\n", mdCell(key), mdCell(r.Path), mdCell(r.SHA256))
	}
	b.WriteString("\n## Environment And Runtimes\n\nPython package/runtime metadata below describes the reference process, not the Go deployment DLL.\n\n")
	writeJSONBlock(&b, q.Environment)
	fmt.Fprintf(&b, "\nGo: %s (%s/%s), onnxruntime_go v1.28.0; native CPU replay intra-op=2, inter-op=1.\n\n- Native runtime version: %s\n- Native DLL path: %s\n- Native DLL SHA-256: %s\n\n", runtime.Version(), runtime.GOOS, runtime.GOARCH, q.NativeReplay.RuntimeVersion, q.NativeReplay.DLLPath, q.NativeReplay.DLLSHA256)
	b.WriteString("## Native Replay\n\nProbe model SHA-256 hashes are checked independently against the frozen --config and Python resource records. Exact output shapes and little-endian float32 data are compared using abs(a-b) <= atol + rtol*abs(Python), with atol/rtol <= 0.001; non-finite values are rejected.\n\n| Probe | Output Shape | Elapsed ms | Max Abs Diff | Passed | Error |\n| --- | --- | ---: | ---: | --- | --- |\n")
	for _, p := range q.NativeReplay.Probes {
		fmt.Fprintf(&b, "| %s | %v | %.3f | %.9g | %v | %s |\n", mdCell(p.ID), p.Shape, p.ElapsedMS, p.MaxAbsDiff, p.Passed, mdCell(p.Error))
	}
	if q.NativeReplay.Error != "" {
		fmt.Fprintf(&b, "\nNative error: %s\n", mdCell(q.NativeReplay.Error))
	}
	s := q.Summary
	b.WriteString("\nGo independently checks manifest identity, ordered case/page coverage, expected faults, NFC/no-newline Unicode edit distances, nearest-line reading order, method flags, and summary counts before accepting the Python quality results below. Any discrepancy is listed under Failures.\n")
	fmt.Fprintf(&b, "\n## Quality Summary\n\nThresholds: overall CER <=5%%; every page CER <=10%%. Reading order and fault cases must pass.\n\n| Metric | Result |\n| --- | --- |\n| Quality passed | %v |\n| Characters / edits | %d / %d |\n| Overall CER | %.4f%% |\n| Maximum page CER | %.4f%% |\n| Reading order passed | %v |\n| Fault cases passed | %v |\n| Image / PDF cases | %d / %d |\n| Python elapsed ms | %.3f |\n\n", s.QualityPassed, s.TotalCharacters, s.TotalEdits, s.CER*100, s.MaxPageCER*100, s.OrderPassed, s.FaultCasesPassed, s.ImageCases, s.PDFCases, s.ElapsedMS)
	b.WriteString("### Memory (Python Runner)\n\n")
	writeJSONBlock(&b, s.Memory)
	b.WriteString("\n## Cases And Reading Order\n\n| Case | Kind / Category | Path | Passed | Elapsed ms | Error | Expected Error |\n| --- | --- | --- | --- | ---: | --- | --- |\n")
	for _, c := range q.Cases {
		fmt.Fprintf(&b, "| %s | %s / %s | %s | %v | %.3f | %s | %s |\n", mdCell(c.ID), mdCell(c.Kind), mdCell(c.Category), mdCell(c.Path), c.Passed, c.ElapsedMS, mdCell(jsonText(c.Error)), mdCell(jsonText(c.ExpectedError)))
	}
	b.WriteString("\n| Case | Page | Method | CER | Edits / Characters | Order Passed | Passed |\n| --- | ---: | --- | ---: | --- | --- | --- |\n")
	for _, c := range q.Cases {
		for _, p := range c.Pages {
			fmt.Fprintf(&b, "| %s | %d | %s | %.4f%% | %d / %d | %v | %v |\n", mdCell(c.ID), p.Page, mdCell(p.Method), p.CER*100, p.Edits, p.ReferenceChars, p.OrderPassed, p.Passed)
		}
	}
	b.WriteString("\n## OCR Configuration\n\n")
	writeJSONBlock(&b, q.OCRConfig)
	b.WriteString("\n## PDF Backend Metadata\n\n")
	writeJSONBlock(&b, q.PDFBackend)
	b.WriteString("\n## Failures\n\n")
	if len(q.Failures) == 0 {
		b.WriteString("None.\n")
	}
	for _, failure := range q.Failures {
		fmt.Fprintf(&b, "- %s\n", mdCell(failure))
	}
	return b.String()
}

func writeJSONBlock(b *strings.Builder, data json.RawMessage) {
	var pretty bytes.Buffer
	// A longer fence keeps arbitrary backend strings from closing the code block.
	fence := "```"
	for strings.Contains(string(data), fence) {
		fence += "`"
	}
	if err := json.Indent(&pretty, data, "", "  "); err != nil {
		pretty.Reset()
		pretty.WriteString("null")
	}
	fmt.Fprintf(b, "%sjson\n%s\n%s\n", fence, pretty.String(), fence)
}
