package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func reconciliationFixture(t *testing.T) (string, qualification) {
	t.Helper()
	manifest := `{"schema_version":1,"cases":[
	{"id":"image","path":"images/a.png","kind":"image","category":"clear","expect_error":"","pages":[{"text":"A\n\u00e9","lines":["A","\u00e9"],"method":"ocr"}]},
	{"id":"pdf","path":"pdfs/a.pdf","kind":"pdf","category":"native","expect_error":"","pages":[{"text":"alpha\nbeta","lines":["alpha","beta"],"method":"text_layer"}]},
	{"id":"encrypted","path":"pdfs/encrypted.pdf","kind":"pdf","category":"fault","expect_error":"encrypted","pages":[]}]}`
	path := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(path, []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	var q qualification
	// Keep the report literal separate from the manifest: neither is derived from
	// the other, so mutations cannot silently redefine the expected inventory.
	report := `{"schema_version":1,"passed":true,"cases":[
	{"id":"image","path":"images/a.png","kind":"image","category":"clear","passed":true,"expected_error":"","pages":[{"page":1,"method":"ocr","method_passed":true,"expected":"A\n\u00e9","text":"A\r\ne\u0301","edits":0,"reference_chars":2,"cer":0,"order_passed":true,"passed":true,"lines":[{"text":"A"},{"text":"e\u0301"}]}]},
	{"id":"pdf","path":"pdfs/a.pdf","kind":"pdf","category":"native","passed":true,"expected_error":"","pages":[{"page":1,"method":"text_layer","method_passed":true,"expected":"alpha\nbeta","text":"alpha\nbeta","edits":0,"reference_chars":9,"cer":0,"order_passed":true,"passed":true,"lines":[{"text":"alpha"},{"text":"beta"}]}]},
	{"id":"encrypted","path":"pdfs/encrypted.pdf","kind":"pdf","category":"fault","passed":true,"expected_error":"encrypted","error":{"code":"encrypted","detail":"password required"},"pages":[]}],
	"summary":{"quality_passed":true,"total_characters":11,"total_edits":0,"cer":0,"max_page_cer":0,"order_passed":true,"fault_cases_passed":true,"image_cases":1,"pdf_cases":2},"probes":[{"id":"det"},{"id":"rec"}]} `
	if err := json.Unmarshal([]byte(report), &q); err != nil {
		t.Fatal(err)
	}
	setManifestHash(t, &q, path)
	return path, q
}

func setManifestHash(t *testing.T, q *qualification, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(data)
	q.ManifestSHA256 = hex.EncodeToString(hash[:])
}

func TestManifestReconciliationRejectsTampering(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*qualification)
	}{
		{"valid_NFC", func(*qualification) {}},
		{"missing_case", func(q *qualification) { q.Cases = q.Cases[:2] }},
		{"missing_page", func(q *qualification) { q.Cases[0].Pages = nil }},
		{"duplicate_case", func(q *qualification) { q.Cases[1] = q.Cases[0] }},
		{"reordered_cases", func(q *qualification) { q.Cases[0], q.Cases[1] = q.Cases[1], q.Cases[0] }},
		{"wrong_path", func(q *qualification) { q.Cases[0].Path = "elsewhere.png" }},
		{"wrong_kind", func(q *qualification) { q.Cases[0].Kind = "pdf" }},
		{"wrong_page_number", func(q *qualification) { q.Cases[0].Pages[0].Page = 2 }},
		{"tampered_total", func(q *qualification) { q.Summary.TotalCharacters++ }},
		{"tampered_total_edits", func(q *qualification) { q.Summary.TotalEdits++ }},
		{"negative_total", func(q *qualification) { q.Summary.TotalCharacters = -1 }},
		{"negative_edits", func(q *qualification) { q.Summary.TotalEdits = -1 }},
		{"negative_page_count", func(q *qualification) { q.Cases[0].Pages[0].ReferenceChars = -1 }},
		{"negative_page_edits", func(q *qualification) { q.Cases[0].Pages[0].Edits = -1 }},
		{"negative_image_count", func(q *qualification) { q.Summary.ImageCases = -1 }},
		{"negative_pdf_count", func(q *qualification) { q.Summary.PDFCases = -1 }},
		{"case_minimum", func(q *qualification) { q.Summary.ImageCases = 0 }},
		{"hidden_omission", func(q *qualification) {
			q.Cases = q.Cases[1:]
			q.Summary.ImageCases, q.Summary.TotalCharacters = 0, 9
		}},
		{"tampered_edits", func(q *qualification) { q.Cases[0].Pages[0].Edits++ }},
		{"tampered_reference_chars", func(q *qualification) { q.Cases[0].Pages[0].ReferenceChars++ }},
		{"tampered_CER", func(q *qualification) { q.Summary.CER = .001 }},
		{"invented_fault", func(q *qualification) { q.Cases[2].Error = json.RawMessage(`{"code":"corrupt","detail":"invented"}`) }},
		{"missing_fault", func(q *qualification) { q.Cases[2].Error = nil }},
		{"fault_expectation", func(q *qualification) { q.Cases[2].ExpectedError = json.RawMessage(`"corrupt"`) }},
		{"normal_as_fault", func(q *qualification) { q.Cases[0].ExpectedError = json.RawMessage(`"encrypted"`) }},
		{"changed_reference", func(q *qualification) { q.Cases[0].Pages[0].Expected = "other" }},
		{"wrong_method", func(q *qualification) { q.Cases[0].Pages[0].Method = "text_layer" }},
		{"fabricated_text", func(q *qualification) { q.Cases[0].Pages[0].Text = "wrong" }},
		{"manifest_hash", func(q *qualification) { q.ManifestSHA256 = strings.Repeat("0", 64) }},
		{"line_order", func(q *qualification) {
			p := &q.Cases[1].Pages[0]
			p.Lines[0], p.Lines[1] = p.Lines[1], p.Lines[0]
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, q := reconciliationFixture(t)
			tc.mutate(&q)
			failures := manifestFailures(&q, path)
			if (len(failures) == 0) != (tc.name == "valid_NFC") {
				t.Fatalf("unexpected validation: %v", failures)
			}
		})
	}
}

func TestRunnerRejectsManifestCoverageEvenWithSuccessfulNativeReplay(t *testing.T) {
	for _, mutation := range []string{"missing_case", "missing_page", "duplicate_case", "tampered_total", "invented_fault"} {
		t.Run(mutation, func(t *testing.T) {
			path, q := reconciliationFixture(t)
			switch mutation {
			case "missing_case":
				q.Cases = q.Cases[:2]
			case "missing_page":
				q.Cases[0].Pages = nil
			case "duplicate_case":
				q.Cases[1] = q.Cases[0]
			case "tampered_total":
				q.Summary.TotalCharacters--
			case "invented_fault":
				q.Cases[2].Error = json.RawMessage(`{"code":"corrupt","detail":"fake"}`)
			}
			dir := t.TempDir()
			opts := options{Manifest: path, Report: filepath.Join(dir, "report.md")}
			launch := func(string, []string, []string) error {
				data, err := json.Marshal(q)
				if err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(dir, "report.json"), data, 0600)
			}
			called := false
			replay := func(*qualification, string, string) nativeReplay { called = true; return nativeReplay{Passed: true} }
			if code := run(opts, launch, replay, &strings.Builder{}); code == 0 || !called {
				t.Fatalf("exit=%d native called=%v", code, called)
			}
			data, err := os.ReadFile(filepath.Join(dir, "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			var saved qualification
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Passed || !saved.NativeReplay.Passed || len(saved.Failures) == 0 {
				t.Fatal("independent rejection or native result missing")
			}
		})
	}
}

func TestIndependentDistanceAndOrder(t *testing.T) {
	for _, tc := range []struct {
		a, b  string
		edits int
	}{
		{"caf\u00e9\r\n", "cafe\u0301", 0}, {"\U0001f600a", "\U0001f600b", 1}, {"abc", "abxy", 2}, {"", "ab", 2},
	} {
		d, err := textDistance(normalizedText(tc.a), normalizedText(tc.b))
		if err != nil || d != tc.edits {
			t.Fatalf("%q / %q: edits=%d err=%v", tc.a, tc.b, d, err)
		}
	}
	if _, err := textDistance([]rune(strings.Repeat("a", maxScoreRunes+1)), nil); err == nil {
		t.Fatal("unbounded scoring accepted")
	}
	if passed, err := lineOrder([]string{"same", "same"}, []lineResult{{Text: "same"}, {Text: "same"}}); passed || err != nil {
		t.Fatalf("nearest-match tie behavior differs from Python: %v %v", passed, err)
	}
}

// Opt-in offline integration check: reads existing artifacts without invoking
// Python, loading the native runtime, or disturbing model comparison timings.
func TestRecordedReportReconciliation(t *testing.T) {
	path := os.Getenv("OCR_CHECK_RECORDED_REPORT")
	if path == "" {
		t.Skip("set OCR_CHECK_RECORDED_REPORT for offline artifact verification")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var q qualification
	if err := json.Unmarshal(data, &q); err != nil {
		t.Fatal(err)
	}
	if failures := manifestFailures(&q, os.Getenv("OCR_CHECK_RECORDED_MANIFEST")); len(failures) != 0 {
		t.Fatalf("recorded report reconciliation failed: %v", failures)
	}
	t.Logf("reconciled %d cases, %d characters, %d edits, CER=%g", len(q.Cases), q.Summary.TotalCharacters, q.Summary.TotalEdits, q.Summary.CER)
}
