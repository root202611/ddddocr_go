package document

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPopplerHelper(t *testing.T) {
	if os.Getenv("PDF_HELPER") != "1" {
		return
	}
	args := os.Args
	for len(args) > 0 && args[0] != "--" {
		args = args[1:]
	}
	args = args[1:]
	tool, args := args[0], args[1:]
	if len(args) == 1 && args[0] == "-v" {
		if os.Getenv("PDF_BAD_VERSION") == "1" {
			fmt.Fprintln(os.Stderr, tool+" version 26.08.0")
			os.Exit(0)
		}
		fmt.Fprintln(os.Stderr, tool+" version 26.09.0")
		os.Exit(0)
	}
	mode := os.Getenv("PDF_MODE")
	switch mode {
	case "syntaxerror", "syntaxoffset":
		fmt.Print("valid native prefix")
		if mode == "syntaxoffset" {
			fmt.Fprint(os.Stderr, "Syntax Error (123): SECRET uploaded bytes\n")
		} else {
			fmt.Fprint(os.Stderr, "Syntax Error: SECRET uploaded bytes\n")
		}
		os.Exit(0)
	case "environment":
		cwd, _ := os.Getwd()
		data, err := io.ReadAll(os.Stdin)
		fmt.Printf("%s|%s|%s|%d|%v", cwd, os.Getenv("LC_ALL"), os.Getenv("LANG"), len(data), err)
		os.Exit(0)
	case "tree", "heartbeat":
		var input string
		for _, arg := range args {
			if filepath.Base(arg) == "input.pdf" {
				input = arg
			}
		}
		if mode == "heartbeat" {
			for {
				f, e := os.OpenFile(input+".heartbeat", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
				if e != nil {
					os.Exit(7)
				}
				_, _ = f.Write([]byte("x"))
				_ = f.Close()
				time.Sleep(10 * time.Millisecond)
			}
		}
		executable, _ := os.Executable()
		child := exec.Command(executable, append([]string{"-test.run=^TestPopplerHelper$", "--", tool}, args...)...)
		child.Env = append(os.Environ(), "PDF_MODE=heartbeat")
		if err := child.Start(); err != nil {
			os.Exit(8)
		}
		_ = os.WriteFile(input+".pid", []byte(strconv.Itoa(child.Process.Pid)), 0600)
		time.Sleep(time.Minute)
	case "hang":
		time.Sleep(time.Minute)
	case "stdout", "stderr":
		f := os.Stdout
		if mode == "stderr" {
			f = os.Stderr
		}
		for {
			_, _ = f.Write([]byte(strings.Repeat("x", 8192)))
		}
	case "exit1":
		fmt.Fprint(os.Stderr, "SECRET upload full text")
		os.Exit(1)
	case "exit3":
		os.Exit(3)
	case "crash":
		os.Exit(77)
	case "invalidutf8":
		_, _ = os.Stdout.Write([]byte{255})
		os.Exit(0)
	case "largeinvalidutf8":
		_, _ = os.Stdout.Write([]byte(strings.Repeat("\xff", 20<<20)))
		os.Exit(0)
	case "invalidmanylines":
		_, _ = os.Stdout.Write([]byte(strings.Repeat("\xff\n", 100001)))
		os.Exit(0)
	}
	switch tool {
	case "pdfinfo":
		if len(args) == 1 {
			switch mode {
			case "encrypted":
				fmt.Print("Pages: 2\nEncrypted: yes (print:yes)\n")
			case "many":
				fmt.Print("Pages: 21\nEncrypted: no\n")
			default:
				fmt.Print("Pages: 2\nEncrypted: no\n")
			}
			break
		}
		text := "Page 1 size: 100 x 200 pts\nPage 2 size: 300 x 400 pts\nPage 1 rot: 90\nPage 2 rot: 0\nPage 1 CropBox: 10 20 110 220\nPage 2 CropBox: 0 0 300 400\n"
		switch mode {
		case "duplicate":
			text += "Page 1 rot: 90\n"
		case "truncated":
			text = strings.ReplaceAll(text, "Page 2 CropBox: 0 0 300 400\n", "")
		case "nan":
			text = strings.ReplaceAll(text, "10 20 110 220", "0 0 NaN 220")
		case "badrotation":
			text = strings.ReplaceAll(text, "rot: 90", "rot: 45")
		}
		fmt.Print(text)
	case "pdfimages":
		fmt.Print("page num type width height color comp bpc enc interp object ID x-ppi y-ppi size ratio\n--------------------------------------------------------------------------------\n 2 0 smask 10 20 gray 1 8 image no 7 0 72 72 100B 1%\n")
	case "pdftotext":
		fmt.Print("  Native spaces  \n\n\f")
	case "pdftoppm":
		output := args[len(args)-1] + ".png"
		if mode == "renderhang" {
			_ = os.WriteFile(output, make([]byte, 4096), 0600)
			time.Sleep(time.Minute)
		}
		_ = os.WriteFile(output, []byte("PNG"), 0600)
	}
	os.Exit(0)
}

func helperBackend(t *testing.T, mode string) (*PopplerBackend, string, *[][]string) {
	t.Helper()
	dir := t.TempDir()
	hashes := map[string]string{}
	calls := new([][]string)
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm", "pdfimages"} {
		body := []byte(tool)
		if err := os.WriteFile(filepath.Join(dir, tool+".exe"), body, 0600); err != nil {
			t.Fatal(err)
		}
		hashes[tool] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	factory := func(tool string, args ...string) *exec.Cmd {
		*calls = append(*calls, append([]string{filepath.Base(tool)}, args...))
		a := append([]string{"-test.run=^TestPopplerHelper$", "--", strings.TrimSuffix(filepath.Base(tool), ".exe")}, args...)
		cmd := exec.Command(executable, a...)
		cmd.Env = append(os.Environ(), "PDF_HELPER=1", "PDF_MODE="+mode)
		return cmd
	}
	b, err := newPopplerBackend(dir, hashes, factory)
	if err != nil {
		t.Fatal(err)
	}
	*calls = nil
	path := filepath.Join(t.TempDir(), "input.pdf")
	if err = os.WriteFile(path, []byte("%PDF-test"), 0600); err != nil {
		t.Fatal(err)
	}
	return b, path, calls
}

func TestPopplerInspectArgumentsAndCropBox(t *testing.T) {
	b, path, calls := helperBackend(t, "")
	info, err := b.Inspect(context.Background(), path, 20)
	if err != nil {
		t.Fatal(err)
	}
	want := PDFInfo{Pages: []PDFPageInfo{{Page: 1, WidthPoints: 100, HeightPoints: 200, Rotation: 90}, {Page: 2, WidthPoints: 300, HeightPoints: 400, HasRaster: true}}}
	if !reflect.DeepEqual(info, want) {
		t.Fatalf("info=%+v", info)
	}
	expected := [][]string{{"pdfinfo.exe", path}, {"pdfinfo.exe", "-f", "1", "-l", "2", "-box", path}, {"pdfimages.exe", "-list", path}}
	if !reflect.DeepEqual(*calls, expected) {
		t.Fatalf("calls=%q", *calls)
	}
}

func TestPopplerRejectsBeforeDetailCommands(t *testing.T) {
	for _, tc := range []struct {
		mode string
		kind Kind
	}{{"encrypted", Unprocessable}, {"many", TooLarge}} {
		t.Run(tc.mode, func(t *testing.T) {
			b, path, calls := helperBackend(t, tc.mode)
			_, err := b.Inspect(context.Background(), path, 20)
			if KindOf(err) != tc.kind || len(*calls) != 1 {
				t.Fatalf("err=%v calls=%q", err, *calls)
			}
		})
	}
}

func TestPopplerStrictMetadata(t *testing.T) {
	for _, mode := range []string{"duplicate", "truncated", "nan", "badrotation"} {
		t.Run(mode, func(t *testing.T) {
			b, path, _ := helperBackend(t, mode)
			_, err := b.Inspect(context.Background(), path, 20)
			if KindOf(err) != Unprocessable {
				t.Fatalf("err=%v", err)
			}
		})
	}
}

func TestPopplerTextPreservesWhitespace(t *testing.T) {
	b, path, calls := helperBackend(t, "")
	text, err := b.ExtractText(context.Background(), path, 2)
	if err != nil || text != "  Native spaces  \n\n" {
		t.Fatalf("text=%q err=%v", text, err)
	}
	want := []string{"pdftotext.exe", "-f", "2", "-l", "2", "-raw", "-enc", "UTF-8", "-eol", "unix", path, "-"}
	if !reflect.DeepEqual((*calls)[0], want) {
		t.Fatal(*calls)
	}
	b, path, _ = helperBackend(t, "invalidutf8")
	_, err = b.ExtractText(context.Background(), path, 1)
	if KindOf(err) != Unprocessable {
		t.Fatalf("err=%v", err)
	}
}

func TestPopplerRejectsZeroExitSyntaxErrors(t *testing.T) {
	for _, mode := range []string{"syntaxerror", "syntaxoffset"} {
		t.Run(mode, func(t *testing.T) {
			b, path, _ := helperBackend(t, mode)
			text, err := b.ExtractText(context.Background(), path, 1)
			if KindOf(err) != Unprocessable || text != "" {
				t.Fatalf("partial corrupt text=%q err=%v", text, err)
			}
			if strings.Contains(pdfErrorChain(err), "SECRET") {
				t.Fatal("native diagnostic leaked")
			}
		})
	}
}

func TestPopplerProcessFailuresAndBounds(t *testing.T) {
	for _, tc := range []struct {
		mode string
		kind Kind
	}{{"exit1", Unprocessable}, {"exit3", Unprocessable}, {"crash", Unavailable}, {"stdout", TooLarge}, {"stderr", TooLarge}, {"hang", Timeout}} {
		t.Run(tc.mode, func(t *testing.T) {
			b, path, _ := helperBackend(t, tc.mode)
			b.outputLimit = 1024
			// Only the timeout case needs a tight deadline. Output/exit assertions
			// must not race Windows loader startup under concurrent package tests.
			b.callTimeout = 5 * time.Second
			if tc.mode == "hang" {
				b.callTimeout = 150 * time.Millisecond
			}
			start := time.Now()
			_, err := b.ExtractText(context.Background(), path, 1)
			if KindOf(err) != tc.kind {
				t.Fatalf("kind=%v err=%v", KindOf(err), err)
			}
			if strings.Contains(fmt.Sprint(err), "SECRET") || time.Since(start) > 3*time.Second {
				t.Fatalf("unsafe/slow error %v", err)
			}
		})
	}
	b, path, _ := helperBackend(t, "hang")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	_, err := b.ExtractText(ctx, path, 1)
	if KindOf(err) != Canceled {
		t.Fatal(err)
	}
}

func TestPopplerPrivateRenderAndLimit(t *testing.T) {
	b, path, calls := helperBackend(t, "")
	out := filepath.Join(filepath.Dir(path), "blank-2.png")
	if err := b.RenderPage(context.Background(), path, 2, 200, out, 100); err != nil {
		t.Fatal(err)
	}
	want := []string{"pdftoppm.exe", "-singlefile", "-f", "2", "-l", "2", "-r", "200", "-cropbox", "-png", path, strings.TrimSuffix(out, ".png")}
	if !reflect.DeepEqual((*calls)[0], want) {
		t.Fatal(*calls)
	}
	for _, invalid := range []string{filepath.Join(t.TempDir(), "blank-2.png"), filepath.Join(filepath.Dir(path), "other.png"), path} {
		if err := b.RenderPage(context.Background(), path, 2, 200, invalid, 100); KindOf(err) != Unprocessable {
			t.Fatalf("invalid=%q err=%v", invalid, err)
		}
	}
	b, path, _ = helperBackend(t, "renderhang")
	out = filepath.Join(filepath.Dir(path), "blank-1.png")
	start := time.Now()
	err := b.RenderPage(context.Background(), path, 1, 200, out, 100)
	if KindOf(err) != TooLarge || time.Since(start) > 3*time.Second {
		t.Fatalf("err=%v", err)
	}
	if _, err = os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("failed output retained: %v", err)
	}
}

func TestPopplerConstructorRejectsMissing(t *testing.T) {
	dir := t.TempDir()
	if b, err := NewPopplerBackend(dir); b != nil || KindOf(err) != Unavailable {
		t.Fatalf("backend=%v err=%v", b, err)
	} else if errors.Unwrap(err) == nil || !strings.Contains(pdfErrorChain(err), dir) {
		t.Fatalf("missing internal path cause: %s", pdfErrorChain(err))
	}
	if _, err := NewPopplerBackend(""); KindOf(err) != Unavailable || errors.Unwrap(err) == nil {
		t.Fatalf("missing config cause: %v", err)
	}
}

func pdfErrorChain(err error) string {
	var parts []string
	for err != nil {
		parts = append(parts, err.Error())
		err = errors.Unwrap(err)
	}
	return strings.Join(parts, " | ")
}

func TestPopplerConstructorCauseDetails(t *testing.T) {
	b, _, _ := helperBackend(t, "")
	hashes := fakePopplerHashes()
	hashes["pdfimages"] = strings.Repeat("0", 64)
	_, err := newPopplerBackend(b.exeDir, hashes, b.command)
	if errors.Unwrap(err) == nil || !strings.Contains(pdfErrorChain(err), "pdfimages.exe") || !strings.Contains(pdfErrorChain(err), "SHA-256") {
		t.Fatalf("hash cause=%s", pdfErrorChain(err))
	}
	factory := func(tool string, args ...string) *exec.Cmd {
		cmd := b.command(tool, args...)
		cmd.Env = append(cmd.Env, "PDF_BAD_VERSION=1")
		return cmd
	}
	_, err = newPopplerBackend(b.exeDir, fakePopplerHashes(), factory)
	if errors.Unwrap(err) == nil || !strings.Contains(pdfErrorChain(err), "pdfinfo.exe") || !strings.Contains(pdfErrorChain(err), popplerVersion) {
		t.Fatalf("version cause=%s", pdfErrorChain(err))
	}
	if strings.Contains(fmt.Sprint(err), b.exeDir) {
		t.Fatal("public error exposes path")
	}
}

func fakePopplerHashes() map[string]string {
	result := map[string]string{}
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm", "pdfimages"} {
		result[tool] = fmt.Sprintf("%x", sha256.Sum256([]byte(tool)))
	}
	return result
}

func TestPopplerConstructorIntegrityAndStartup(t *testing.T) {
	b, _, _ := helperBackend(t, "")
	hashes := fakePopplerHashes()
	bad := fakePopplerHashes()
	bad["pdfimages"] = strings.Repeat("0", 64)
	if _, err := newPopplerBackend(b.exeDir, bad, b.command); KindOf(err) != Unavailable {
		t.Fatalf("hash=%v", err)
	}
	calls := 0
	factory := func(tool string, args ...string) *exec.Cmd {
		calls++
		cmd := b.command(tool, args...)
		cmd.Env = append(cmd.Env, "PDF_BAD_VERSION=1")
		return cmd
	}
	if _, err := newPopplerBackend(b.exeDir, hashes, factory); KindOf(err) != Unavailable || calls != 1 {
		t.Fatalf("version err=%v calls=%d", err, calls)
	}
	factory = func(tool string, args ...string) *exec.Cmd {
		return exec.Command(filepath.Join(b.exeDir, "missing-loader.exe"), args...)
	}
	if _, err := newPopplerBackend(b.exeDir, hashes, factory); KindOf(err) != Unavailable {
		t.Fatalf("loader=%v", err)
	}
	if err := os.Remove(b.tools["pdftotext"]); err != nil {
		t.Fatal(err)
	}
	if _, err := newPopplerBackend(b.exeDir, hashes, b.command); KindOf(err) != Unavailable {
		t.Fatalf("missing=%v", err)
	}
}

func TestPopplerRuntimeRemovedToolAndEnvironment(t *testing.T) {
	b, path, _ := helperBackend(t, "environment")
	text, err := b.ExtractText(context.Background(), path, 1)
	if err != nil || text != b.exeDir+"|C|C|0|<nil>" {
		t.Fatalf("env=%q err=%v", text, err)
	}
	if err = os.Remove(b.tools["pdftotext"]); err != nil {
		t.Fatal(err)
	}
	_, err = b.ExtractText(context.Background(), path, 1)
	if KindOf(err) != Unavailable {
		t.Fatalf("removed=%v", err)
	}
	if errors.Unwrap(err) == nil || !strings.Contains(pdfErrorChain(err), "pdftotext.exe") {
		t.Fatalf("removed tool cause=%s", pdfErrorChain(err))
	}
}

func TestPopplerCancellationReapsTree(t *testing.T) {
	b, path, _ := helperBackend(t, "tree")
	original := b.command
	var process *exec.Cmd
	b.command = func(tool string, args ...string) *exec.Cmd { process = original(tool, args...); return process }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := b.ExtractText(ctx, path, 1); done <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if st, err := os.Stat(path + ".heartbeat"); err == nil && st.Size() > 0 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("child did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if KindOf(err) != Canceled {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not reap")
	}
	if process.ProcessState == nil {
		t.Fatal("parent not waited")
	}
	first, err := os.Stat(path + ".heartbeat")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(120 * time.Millisecond)
	second, err := os.Stat(path + ".heartbeat")
	if err != nil || first.Size() != second.Size() {
		t.Fatalf("orphan still writing: %v", err)
	}
}

func TestPopplerStrictParserTables(t *testing.T) {
	for _, summary := range []string{"Pages: 1\n", "Pages: 1\nEncrypted: no\nPages: 1\n", "Pages: 1\nEncrypted: no\nEncrypted: no\n", "Pages: 0\nEncrypted: no\n", "Pages: NaN\nEncrypted: no\n", "Pages: 1\nEncrypted: unknown\n"} {
		if _, err := parsePDFSummary(summary, 20); KindOf(err) != Unprocessable {
			t.Fatalf("summary %q err=%v", summary, err)
		}
	}
	valid := "Page 1 size: 100 x 200 pts\nPage 1 rot: 0\nPage 1 CropBox: -10 -20 90 180\n"
	for _, details := range []string{strings.ReplaceAll(valid, "100 x", "0 x"), strings.ReplaceAll(valid, "100 x", "Inf x"), strings.ReplaceAll(valid, "90 180", "-10 180"), strings.ReplaceAll(valid, "Page 1 rot: 0\n", ""), valid + "Page 2 rot: 0\n", valid + "Page 1 CropBox: -10 -20 90 180\n"} {
		if _, err := parsePDFPages(details, 1); KindOf(err) != Unprocessable {
			t.Fatalf("details=%q err=%v", details, err)
		}
	}
	header := "page num type width height color comp bpc enc interp object ID x-ppi y-ppi size ratio\n--------\n"
	row := "1 0 mask 10 20 gray 1 1 image no 7 0 72 72 100B 1%\n"
	for _, listing := range []string{"", row, header + row + row, header + strings.ReplaceAll(row, "1 0 mask", "3 0 mask"), header + strings.ReplaceAll(row, "10 20", "0 20"), header + "1 0 image 10 20\n", "page num type\n--------\n"} {
		if err := parsePDFImages(listing, make([]PDFPageInfo, 2)); KindOf(err) != Unprocessable {
			t.Fatalf("listing=%q err=%v", listing, err)
		}
	}
	for _, typ := range []string{"image", "mask", "smask", "stencil"} {
		pages := make([]PDFPageInfo, 2)
		if err := parsePDFImages(header+strings.ReplaceAll(row, "mask", typ), pages); err != nil || !pages[0].HasRaster || pages[1].HasRaster {
			t.Fatalf("type=%s err=%v pages=%+v", typ, err, pages)
		}
	}
}

func TestPopplerPreciseCropSizeAndInlineImages(t *testing.T) {
	pages, err := parsePDFPages("Page 1 size: 72.001 x 72.001 pts\nPage 1 rot: 0\nPage 1 CropBox: 0.00 0.00 72.00 72.00\n", 1)
	if err != nil || pages[0].WidthPoints != 72.001 || pages[0].HeightPoints != 72.001 {
		t.Fatalf("precise size=%+v err=%v", pages, err)
	}
	listing := "page num type width height color comp bpc enc interp object ID x-ppi y-ppi size ratio\n--------\n1 0 image 1 1 rgb 3 8 image no [inline] 72 72 3B 100%\n"
	pages = make([]PDFPageInfo, 1)
	if err = parsePDFImages(listing, pages); err != nil || !pages[0].HasRaster {
		t.Fatalf("inline=%+v err=%v", pages, err)
	}
}
