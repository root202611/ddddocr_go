package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShapeElements(t *testing.T) {
	for _, shape := range [][]int64{nil, {}, {0}, {-1}, {2, 0}, {math.MaxInt64, 2}, {maxTensorElements + 1}, {1, 1, 1, 1, 1, 1, 1, 1, 1}} {
		if _, err := shapeElements(shape); err == nil {
			t.Errorf("accepted invalid shape %v", shape)
		}
	}
	if n, err := shapeElements([]int64{1, 3, 4}); err != nil || n != 12 {
		t.Fatalf("valid shape: %d, %v", n, err)
	}
}

func TestCompareFloats(t *testing.T) {
	for _, tc := range []struct {
		name       string
		got, want  []float32
		atol, rtol float64
		ok         bool
	}{
		{"absolute", []float32{0.0009}, []float32{0}, .001, .001, true},
		{"relative", []float32{100.09}, []float32{100}, .001, .001, true},
		{"outside", []float32{1.01}, []float32{1}, .001, .001, false},
		{"uses_reference", []float32{1.0010005}, []float32{1}, 0, .001, false},
		{"exact_zero", []float32{0}, []float32{0}, 0, 0, true},
		{"nan", []float32{float32(math.NaN())}, []float32{1}, .001, .001, false},
		{"reference_inf", []float32{1}, []float32{float32(math.Inf(1))}, .001, .001, false},
		{"length", []float32{1}, []float32{1, 2}, .001, .001, false},
		{"empty", nil, nil, .001, .001, false},
		{"negative_tolerance", []float32{1}, []float32{1}, -.1, .001, false},
		{"nan_tolerance", []float32{1}, []float32{1}, math.NaN(), .001, false},
		{"inflated_tolerance", []float32{1}, []float32{1}, 1, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := compareFloats(tc.got, tc.want, tc.atol, tc.rtol)
			if (err == nil) != tc.ok {
				t.Fatalf("error = %v, want success %v", err, tc.ok)
			}
		})
	}
	max, err := compareFloats([]float32{1, 3}, []float32{0, 1}, .001, .001)
	if err == nil || max != 2 {
		t.Fatalf("max difference = %v, error %v", max, err)
	}
}

func TestReadTensor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tensor.f32")
	for _, tc := range []struct {
		data []byte
		ok   bool
	}{
		{[]byte{0, 0, 128, 63}, true}, {nil, false}, {[]byte{0, 0, 0}, false},
		{make([]byte, 8), false}, {[]byte{0, 0, 128, 127}, false}, {[]byte{0, 0, 192, 127}, false},
	} {
		if err := os.WriteFile(path, tc.data, 0600); err != nil {
			t.Fatal(err)
		}
		data, err := readTensor(path, []int64{1})
		if (err == nil) != tc.ok {
			t.Fatalf("bytes %v: %v", tc.data, err)
		}
		if tc.ok && data[0] != 1 {
			t.Fatalf("wrong endian: %v", data)
		}
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	err = f.Truncate(maxTensorElements*4 + 4)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := readTensor(path, []int64{1}); err == nil {
		t.Fatal("accepted oversized file")
	}
}

func TestValidateProbes(t *testing.T) {
	valid := []probe{{ID: "det"}, {ID: "rec"}}
	if err := validateProbes(valid); err != nil {
		t.Fatal(err)
	}
	for _, probes := range [][]probe{nil, valid[:1], {{ID: "det"}, {ID: "det"}}, {{ID: "det"}, {ID: "other"}}, append(valid, valid[0])} {
		if err := validateProbes(probes); err == nil {
			t.Fatalf("accepted %v", probes)
		}
	}
}

func successfulReport() qualification {
	return qualification{SchemaVersion: 1, Passed: true, Summary: summary{QualityPassed: true, OrderPassed: true, FaultCasesPassed: true}, Probes: []probe{{ID: "det"}, {ID: "rec"}}}
}

func TestRunnerFreshnessAndFailure(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		fresh, fail, replayOK bool
		want                  int
	}{
		{"stale_success", false, true, true, 1},
		{"missing_fresh_report", false, false, true, 1},
		{"failed_with_fresh_report", true, true, true, 1},
		{"native_failure", true, false, false, 1},
		{"success", true, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			manifest, q := reconciliationFixture(t)
			opts := options{Manifest: manifest, Config: "resources.json", Python: "fake-python", ORT: "runtime.dll", Report: filepath.Join(dir, "report.md")}
			output := filepath.Join(dir, "report.json")
			stale, _ := json.Marshal(q)
			if err := os.WriteFile(output, stale, 0600); err != nil {
				t.Fatal(err)
			}
			calledReplay := false
			runner := func(python string, args, env []string) error {
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("stale output still present: %v", err)
				}
				if python != "fake-python" || !strings.Contains(strings.Join(args, " "), "-u scripts/documentcheck/qualify.py --manifest "+manifest+" --config resources.json --output "+output+" --probe-dir .cache/documentcheck/probes") {
					t.Fatalf("unexpected invocation %q %v", python, args)
				}
				if !strings.Contains(strings.Join(env, "\n"), "PYTHONUTF8=1") {
					t.Fatal("missing UTF-8 environment")
				}
				if tc.fresh {
					if err := os.WriteFile(output, stale, 0600); err != nil {
						t.Fatal(err)
					}
				}
				if tc.fail {
					return errors.New("runner exited 7")
				}
				return nil
			}
			replay := func(q *qualification, dll, config string) nativeReplay {
				calledReplay = true
				if dll != opts.ORT {
					t.Fatalf("native DLL argument = %q, want %q", dll, opts.ORT)
				}
				if config != opts.Config {
					t.Fatalf("native config argument = %q, want %q", config, opts.Config)
				}
				return nativeReplay{Passed: tc.replayOK, RuntimeVersion: "test-only", Error: map[bool]string{false: "native mismatch"}[tc.replayOK]}
			}
			var log bytes.Buffer
			if code := run(opts, runner, replay, &log); code != tc.want {
				t.Fatalf("exit %d want %d: %s", code, tc.want, &log)
			}
			if calledReplay != tc.fresh {
				t.Fatalf("replay called = %v", calledReplay)
			}
			data, err := os.ReadFile(output)
			if err != nil {
				t.Fatal(err)
			}
			var saved qualification
			if err := json.Unmarshal(data, &saved); err != nil {
				t.Fatal(err)
			}
			if saved.Passed != (tc.want == 0) {
				t.Fatalf("report passed=%v", saved.Passed)
			}
			md, err := os.ReadFile(opts.Report)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(md), "synthetic") || !strings.Contains(string(md), "NAS") {
				t.Fatal("scope caveat missing")
			}
		})
	}
}

func TestModelHashMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.onnx")
	if err := os.WriteFile(path, []byte("not a model"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	frozen := map[string]resource{"det": {SHA256: hash}}
	if err := verifyModel(probe{ID: "det", ModelPath: path}, map[string]resource{"det": {SHA256: strings.Repeat("0", 64)}}, frozen); err == nil {
		t.Fatal("accepted wrong model hash")
	}
	if err := verifyModel(probe{ID: "det", ModelPath: path}, map[string]resource{"det": {SHA256: hash}}, frozen); err != nil {
		t.Fatal(err)
	}
	for _, resources := range []map[string]resource{nil, {"det": {SHA256: "invalid"}}, {"det": {SHA256: "aa"}}} {
		if err := verifyModel(probe{ID: "det", ModelPath: path}, resources, frozen); err == nil {
			t.Fatalf("accepted absent/invalid resource hash: %v", resources)
		}
	}
	if err := verifyModel(probe{ID: "det", ModelPath: filepath.Join(t.TempDir(), "missing.onnx")}, map[string]resource{"det": {SHA256: hash}}, frozen); err == nil {
		t.Fatal("accepted missing model")
	}
}

func TestCompareTensorShapes(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		shape, expectedShape []int64
		data, expected       []float32
		ok                   bool
	}{
		{"same", []int64{1, 2}, []int64{1, 2}, []float32{1, 2}, []float32{1, 2}, true},
		{"same_elements_different_dimensions", []int64{2, 1}, []int64{1, 2}, []float32{1, 2}, []float32{1, 2}, false},
		{"wrong_data_length", []int64{1, 2}, []int64{1, 2}, []float32{1}, []float32{1}, false},
		{"zero", []int64{0}, []int64{0}, nil, nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := compareTensor(tc.shape, tc.data, tc.expectedShape, tc.expected, .001, .001)
			if (err == nil) != tc.ok {
				t.Fatalf("error=%v, want success=%v", err, tc.ok)
			}
		})
	}
}

func TestPreserveRunnerMetadata(t *testing.T) {
	dir := t.TempDir()
	manifest, q := reconciliationFixture(t)
	opts := options{Manifest: manifest, Report: filepath.Join(dir, "qualification.md")}
	document, _ := json.Marshal(q)
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(document, &raw); err != nil {
		t.Fatal(err)
	}
	raw["resources"] = json.RawMessage(`{"det":{"path":"det.onnx","sha256":"abc","license":"retained","opsets":[{"domain":"","version":11}],"inputs":[{"name":"x","shape":[1,3,48,320]}],"outputs":[{"name":"y"}]}}`)
	var cases []map[string]any
	if err := json.Unmarshal(raw["cases"], &cases); err != nil {
		t.Fatal(err)
	}
	line := cases[0]["pages"].([]any)[0].(map[string]any)["lines"].([]any)[0].(map[string]any)
	line["score"], line["box"] = .99, [][]int{{0, 0}, {1, 1}}
	raw["cases"], _ = json.Marshal(cases)
	raw["extra_provenance"] = json.RawMessage(`{"large_integer":9007199254740993}`)
	launch := func(_ string, _ []string, _ []string) error {
		data, err := json.Marshal(raw)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "qualification.json"), data, 0600)
	}
	if code := run(opts, launch, func(*qualification, string, string) nativeReplay { return nativeReplay{Passed: true} }, &bytes.Buffer{}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	data, err := os.ReadFile(filepath.Join(dir, "qualification.json"))
	if err != nil {
		t.Fatal(err)
	}
	var merged map[string]json.RawMessage
	if err := json.Unmarshal(data, &merged); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"resources", "cases", "extra_provenance"} {
		var got, want bytes.Buffer
		if err := json.Compact(&got, merged[key]); err != nil {
			t.Fatal(err)
		}
		if err := json.Compact(&want, raw[key]); err != nil {
			t.Fatal(err)
		}
		if got.String() != want.String() {
			t.Fatalf("%s changed: %s", key, &got)
		}
	}
}

func TestQualityGates(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*qualification)
	}{
		{"schema", func(q *qualification) { q.SchemaVersion = 2 }},
		{"overall_CER", func(q *qualification) { q.Summary.CER = .05001 }},
		{"page_CER", func(q *qualification) { q.Summary.MaxPageCER = .10001 }},
		{"nonfinite", func(q *qualification) { q.Summary.CER = math.NaN() }},
		{"order", func(q *qualification) { q.Summary.OrderPassed = false }},
		{"fault_cases", func(q *qualification) { q.Summary.FaultCasesPassed = false }},
		{"case_failure", func(q *qualification) { q.Cases = []caseResult{{ID: "failed", Error: json.RawMessage(`"boom"`)}} }},
		{"page_order", func(q *qualification) {
			q.Cases = []caseResult{{ID: "page", Passed: true, Pages: []pageResult{{Page: 1, Passed: true}}}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := successfulReport()
			tc.mutate(&q)
			if len(reportedQualityFailures(&q)) == 0 {
				t.Fatal("quality failure accepted")
			}
		})
	}
	q := successfulReport()
	q.Summary.CER, q.Summary.MaxPageCER = .05, .10
	if failures := reportedQualityFailures(&q); len(failures) != 0 {
		t.Fatalf("threshold boundary rejected: %v", failures)
	}
}

func TestPythonEnvOverridesExistingValues(t *testing.T) {
	env := pythonEnv([]string{"KEEP=yes", "PythonUtf8=0", "PYTHONIOENCODING=ascii"})
	if strings.Join(env, ";") != "KEEP=yes;PYTHONUTF8=1;PYTHONIOENCODING=utf-8" {
		t.Fatalf("unexpected environment %v", env)
	}
}

func TestMissingRuntimeFailsWithoutSkipping(t *testing.T) {
	q := successfulReport()
	r := replayNative(&q, filepath.Join(t.TempDir(), "missing.dll"), "missing-config.json")
	if r.Passed || r.Error == "" {
		t.Fatalf("missing native runtime did not fail: %+v", r)
	}
}

func TestMalformedRunnerReportCannotPass(t *testing.T) {
	for _, document := range []string{"null", "[]", "{broken", `{}`, `{"schema_version":1,"passed":true}`} {
		t.Run(document, func(t *testing.T) {
			dir := t.TempDir()
			opts := options{Report: filepath.Join(dir, "report.md")}
			launch := func(string, []string, []string) error {
				return os.WriteFile(filepath.Join(dir, "report.json"), []byte(document), 0600)
			}
			var log bytes.Buffer
			code := run(opts, launch, func(*qualification, string, string) nativeReplay { return nativeReplay{Passed: true} }, &log)
			if code == 0 {
				t.Fatalf("malformed/incomplete report passed: %s", &log)
			}
			data, err := os.ReadFile(filepath.Join(dir, "report.json"))
			if err != nil {
				t.Fatal(err)
			}
			var q qualification
			if err := json.Unmarshal(data, &q); err != nil {
				t.Fatal(err)
			}
			if q.Passed || len(q.Failures) == 0 {
				t.Fatalf("missing failure information: %s", data)
			}
		})
	}
}

func TestMarkdownContainsQualificationEvidence(t *testing.T) {
	q := successfulReport()
	q.Resources = map[string]resource{"det": {Path: "det.onnx", SHA256: "model-hash"}}
	q.Environment = json.RawMessage(`{"python":"reference-runtime"}`)
	q.Summary.Memory = json.RawMessage(`{"peak_rss_bytes":12345}`)
	q.PDFBackend = json.RawMessage(`{"version":"pdf-backend-version"}`)
	q.NativeReplay = nativeReplay{RuntimeVersion: "native-runtime-version", DLLSHA256: "dll-hash", DLLPath: "native.dll", Probes: []probeReplay{{ID: "det", Shape: []int64{1, 2}, MaxAbsDiff: .0001}}}
	q.Cases = []caseResult{{ID: "fault|case", Error: json.RawMessage(`"failure\nmessage"`), ExpectedError: json.RawMessage(`"bad input"`), Pages: []pageResult{{Page: 1}}}}
	q.Failures = []string{"all-failures-retained"}
	md := renderMarkdown(&q)
	for _, want := range []string{"model-hash", "reference-runtime", "native-runtime-version", "dll-hash", "peak_rss_bytes", "12345", "pdf-backend-version", "fault\\|case", "failure<br>message", "bad input", "all-failures-retained", "<=5%", "<=10%", "Order Passed", "production Go", "NAS", "target-machine"} {
		if !strings.Contains(md, want) {
			t.Errorf("missing Markdown evidence %q", want)
		}
	}
}

func TestRunnerObjectErrorAndEncryptedExpectation(t *testing.T) {
	for _, qualityPassed := range []bool{true, false} {
		dir := t.TempDir()
		manifest, q := reconciliationFixture(t)
		q.Passed, q.Summary.QualityPassed = qualityPassed, qualityPassed
		q.Cases[2].Error = json.RawMessage(`{"code":"encrypted","detail":"encrypted|input <script>"}`)
		encoded, err := json.Marshal(q)
		if err != nil {
			t.Fatal(err)
		}
		var document map[string]json.RawMessage
		if err := json.Unmarshal(encoded, &document); err != nil {
			t.Fatal(err)
		}
		document["limitations"] = json.RawMessage(`["synthetic qualification only"]`)
		encoded, err = json.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		var parsed qualification
		if err := json.Unmarshal(encoded, &parsed); err != nil {
			t.Fatalf("object error broke runner schema: %v", err)
		}
		if string(parsed.Cases[2].ExpectedError) != `"encrypted"` {
			t.Fatal("encrypted expected_error changed")
		}
		opts := options{Manifest: manifest, Report: filepath.Join(dir, "report.md")}
		launch := func(string, []string, []string) error {
			return os.WriteFile(filepath.Join(dir, "report.json"), encoded, 0600)
		}
		called := false
		replay := func(*qualification, string, string) nativeReplay { called = true; return nativeReplay{Passed: true} }
		code := run(opts, launch, replay, &bytes.Buffer{})
		if !called || (code == 0) != qualityPassed {
			t.Fatalf("quality=%v replay=%v exit=%d", qualityPassed, called, code)
		}
		md, err := os.ReadFile(opts.Report)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(md), "encrypted\\|input") || strings.Contains(string(md), "<script>") {
			t.Fatalf("unsafe or missing object error: %s", md)
		}
		merged, err := os.ReadFile(filepath.Join(dir, "report.json"))
		if err != nil {
			t.Fatal(err)
		}
		var saved map[string]json.RawMessage
		if err := json.Unmarshal(merged, &saved); err != nil {
			t.Fatal(err)
		}
		var cases []struct {
			Error         map[string]string `json:"error"`
			ExpectedError string            `json:"expected_error"`
		}
		if err := json.Unmarshal(saved["cases"], &cases); err != nil {
			t.Fatal(err)
		}
		if len(cases) != 3 || cases[2].Error["code"] != "encrypted" || cases[2].ExpectedError != "encrypted" {
			t.Fatalf("object error or expectation changed: %s", saved["cases"])
		}
		var native nativeReplay
		if err := json.Unmarshal(saved["native_replay"], &native); err != nil {
			t.Fatal(err)
		}
		if !native.Passed {
			t.Fatal("quality failure prevented recording successful native replay")
		}
		if !bytes.Equal(saved["limitations"], document["limitations"]) {
			var a, b bytes.Buffer
			_ = json.Compact(&a, saved["limitations"])
			_ = json.Compact(&b, document["limitations"])
			if a.String() != b.String() {
				t.Fatal("runner limitations lost")
			}
		}
	}
}

func TestJSONErrorRendering(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"", ""}, {"null", ""}, {`"legacy string"`, "legacy string"},
		{`{ "code": "encrypted", "detail": "password required" }`, `{"code":"encrypted","detail":"password required"}`},
	} {
		if got := jsonText(json.RawMessage(tc.raw)); got != tc.want {
			t.Fatalf("jsonText(%q)=%q, want %q", tc.raw, got, tc.want)
		}
	}
	if got := mdCell(jsonText(json.RawMessage(`"<script>|\nnext"`))); got != "&lt;script&gt;\\|<br>next" {
		t.Fatalf("unsafe error rendering: %s", got)
	}
}

func TestFrozenConfigPinsModelsIndependently(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "probe.onnx")
	if err := os.WriteFile(model, []byte("model fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	hash, err := fileSHA256(model)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "resources.json")
	writeConfig := func(detHash string) {
		t.Helper()
		data, err := json.Marshal(map[string]any{"schema_version": 1, "models": map[string]resource{
			"det": {Path: model, SHA256: detHash}, "rec": {Path: model, SHA256: hash},
		}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(hash)
	frozen, err := readFrozenResources(path)
	if err != nil {
		t.Fatal(err)
	}
	python := map[string]resource{"det": {SHA256: hash}}
	p := probe{ID: "det", ModelPath: model}
	if err := verifyModel(p, python, frozen); err != nil {
		t.Fatal(err)
	}
	writeConfig(strings.Repeat("0", 64))
	frozen, err = readFrozenResources(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyModel(p, python, frozen); err == nil || !strings.Contains(err.Error(), "frozen config") {
		t.Fatalf("Python-matching model escaped frozen config pin: %v", err)
	}
	if _, err := readFrozenResources(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("accepted missing frozen config")
	}
	for _, data := range []string{`{}`, `{"schema_version":2,"models":{}}`, `{"schema_version":1,"models":{"det":{"sha256":"bad"}}}`} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readFrozenResources(path); err == nil {
			t.Fatalf("accepted invalid frozen config: %s", data)
		}
	}
}
