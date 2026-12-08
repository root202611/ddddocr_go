// Package releasepack creates an allowlisted, checksum-verified Windows folder.
package releasepack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type File struct {
	Source string `json:"source,omitempty"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

type Catalog struct {
	SchemaVersion int    `json:"schema_version"`
	Platform      string `json:"platform"`
	Files         []File `json:"files"`
}

type Manifest struct {
	SchemaVersion int    `json:"schema_version"`
	Platform      string `json:"platform"`
	GoVersion     string `json:"go_version"`
	Files         []File `json:"files"`
}

const GoVersion = "go1.25.0"

var RequiredAssets = []string{
	"onnxruntime.dll", "common_old.onnx", "common_old.charset.json",
	"msvcp140.dll", "msvcp140_1.dll", "vcruntime140.dll", "vcruntime140_1.dll",
	"models/document/ch_PP-OCRv5_mobile_det.onnx", "models/document/ch_PP-OCRv5_rec_mobile_infer.onnx", "models/document/ppocrv5_dict.txt",
	"tools/poppler/Library/bin/pdfinfo.exe", "tools/poppler/Library/bin/pdftotext.exe", "tools/poppler/Library/bin/pdftoppm.exe", "tools/poppler/Library/bin/pdfimages.exe",
	"tools/poppler/release-distribution.json", "tools/poppler/wrapper-LICENSE", "tools/poppler/conda-notices.json",
	"licenses/onnxruntime-1.25.0/LICENSE", "licenses/onnxruntime-1.25.0/ThirdPartyNotices.txt",
	"licenses/go-1.25.0/LICENSE", "licenses/go-1.25.0/PATENTS", "licenses/SOURCES.json",
	"licenses/ddddocr-cc3351e0/LICENSE", "licenses/rapidocr-3.4.2/LICENSE", "licenses/paddleocr-3.0.0/LICENSE", "licenses/rapidocr-modelscope-v3.4.0/MODEL_CARD.md",
}

func complete(files []File, read func(File) ([]byte, error), binary bool) error {
	entries := make(map[string]File, len(files))
	for _, file := range files {
		entries[strings.ToLower(file.Path)] = file
	}
	required := append([]string(nil), RequiredAssets...)
	for _, name := range Templates {
		required = append(required, name)
	}
	if binary {
		required = append(required, "ocr_api.exe")
	}
	for _, name := range required {
		if _, ok := entries[strings.ToLower(name)]; !ok {
			return fmt.Errorf("required package component omitted: %s", name)
		}
	}
	data, err := read(entries["tools/poppler/release-distribution.json"])
	if err != nil {
		return err
	}
	var inventory []File
	if err := json.Unmarshal(data, &inventory); err != nil {
		return fmt.Errorf("PDF distribution inventory: %w", err)
	}
	if len(inventory) == 0 {
		return fmt.Errorf("empty PDF distribution inventory")
	}
	if err := checkFiles(inventory); err != nil {
		return err
	}
	for _, file := range inventory {
		name := "tools/poppler/" + file.Path
		entry, ok := entries[strings.ToLower(name)]
		if !ok || entry.Bytes != file.Bytes || !strings.EqualFold(entry.SHA256, file.SHA256) {
			return fmt.Errorf("PDF dependency missing or inconsistent: %s", name)
		}
	}
	return nil
}

var Templates = map[string]string{
	"scripts/release/start.ps1":               "start.ps1",
	"scripts/release/start-document.bat":      "start-document.bat",
	"scripts/release/start-legacy.bat":        "start-legacy.bat",
	"scripts/release/verify-release.ps1":      "verify-release.ps1",
	"scripts/release/ocr.config.example.psd1": "ocr.config.example.psd1",
	"scripts/release/PROVENANCE.md":           "PROVENANCE.md",
	"docs/deeptutor-ocr-operations.md":        "OPERATIONS.md",
}

func relative(name string) error {
	if name == "" || strings.ContainsAny(name, "\\:\x00\r\n") || strings.HasPrefix(name, "/") || path.Clean(name) != name {
		return fmt.Errorf("unsafe relative path %q", name)
	}
	for _, part := range strings.Split(name, "/") {
		if part == "." || part == ".." || strings.TrimRight(part, " .") != part || strings.ContainsAny(part, `<>"|?*`) {
			return fmt.Errorf("unsafe path component %q", part)
		}
		base := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" || (len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9') {
			return fmt.Errorf("reserved Windows path %q", part)
		}
	}
	return nil
}

func inside(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func regular(root, name string) (string, error) {
	if err := relative(name); err != nil {
		return "", err
	}
	current := root
	parts := strings.Split(name, "/")
	for i, part := range parts {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 || (i < len(parts)-1 && !info.IsDir()) || (i == len(parts)-1 && !info.Mode().IsRegular()) {
			return "", fmt.Errorf("not a regular, non-link resource: %s", name)
		}
	}
	return current, nil
}

func digest(file string) (string, int64, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

func validate(file File) error {
	if err := relative(file.Path); err != nil {
		return err
	}
	if file.Source != "" {
		if err := relative(file.Source); err != nil {
			return err
		}
	}
	decoded, err := hex.DecodeString(file.SHA256)
	if err != nil || len(decoded) != 32 || file.Bytes < 0 {
		return fmt.Errorf("invalid SHA-256 or size for %s", file.Path)
	}
	return nil
}

func checkFiles(files []File) error {
	names := make([]string, 0, len(files))
	for _, file := range files {
		if err := validate(file); err != nil {
			return err
		}
		names = append(names, strings.ToLower(file.Path))
	}
	sort.Strings(names)
	for i := 1; i < len(names); i++ {
		if names[i] == names[i-1] || strings.HasPrefix(names[i], names[i-1]+"/") {
			return fmt.Errorf("duplicate or conflicting package path: %s", names[i])
		}
	}
	return nil
}

func Load(root, name string) (Catalog, error) {
	file, err := regular(root, name)
	if err != nil {
		return Catalog{}, err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return Catalog{}, err
	}
	var catalog Catalog
	if err := json.Unmarshal(data, &catalog); err != nil {
		return Catalog{}, err
	}
	if catalog.SchemaVersion != 1 || catalog.Platform != "windows/amd64" || len(catalog.Files) == 0 {
		return Catalog{}, fmt.Errorf("unsupported or empty release catalog")
	}
	return catalog, nil
}

// Build refuses existing outputs; no unrelated release folder is removed or copied.
// The build callback makes failure handling testable without a Go compiler/model.
func Build(ctx context.Context, root, out string, catalog Catalog, build func(context.Context, string, string) error) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	if inside(root, out) && (!inside(filepath.Join(root, "release"), out) || strings.EqualFold(out, filepath.Join(root, "release"))) {
		return fmt.Errorf("output must be a new child of release/ or an explicit external directory")
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		return fmt.Errorf("output already exists or is inaccessible: %s", out)
	}
	if catalog.SchemaVersion != 1 || catalog.Platform != "windows/amd64" || len(catalog.Files) == 0 {
		return fmt.Errorf("unsupported or empty release catalog")
	}
	files := append([]File(nil), catalog.Files...)
	for i := range files {
		if files[i].Source == "" {
			return fmt.Errorf("missing source for %s", files[i].Path)
		}
		if strings.EqualFold(files[i].Path, "manifest.json") || strings.EqualFold(files[i].Path, "ocr_api.exe") {
			return fmt.Errorf("reserved output %s", files[i].Path)
		}
	}
	for source, target := range Templates {
		file, err := regular(root, source)
		if err != nil {
			return fmt.Errorf("required template: %w", err)
		}
		hash, n, err := digest(file)
		if err != nil {
			return err
		}
		files = append(files, File{source, target, hash, n})
	}
	if err := checkFiles(files); err != nil {
		return err
	}
	if err := complete(files, func(file File) ([]byte, error) {
		name, err := regular(root, file.Source)
		if err != nil {
			return nil, err
		}
		return os.ReadFile(name)
	}, false); err != nil {
		return err
	}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		source, err := regular(root, file.Source)
		if err != nil {
			return fmt.Errorf("required asset %s: %w", file.Source, err)
		}
		hash, n, err := digest(source)
		if err != nil {
			return err
		}
		if n != file.Bytes || !strings.EqualFold(hash, file.SHA256) {
			return fmt.Errorf("asset checksum/size mismatch: %s", file.Source)
		}
	}
	parent := filepath.Dir(out)
	if err := os.MkdirAll(parent, 0755); err != nil {
		return err
	}
	resolved, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return err
	}
	if !strings.EqualFold(resolved, parent) {
		return fmt.Errorf("output parent contains a link: %s", parent)
	}
	stage, err := os.MkdirTemp(parent, ".ocr-release-stage-")
	if err != nil {
		return err
	}
	defer func() {
		// Only this invocation's resolved sibling stage may be removed recursively.
		if filepath.Dir(stage) == parent && strings.HasPrefix(filepath.Base(stage), ".ocr-release-stage-") {
			_ = os.RemoveAll(stage)
		}
	}()
	if err := build(ctx, root, filepath.Join(stage, "ocr_api.exe")); err != nil {
		return fmt.Errorf("build server: %w", err)
	}
	binary, err := regular(stage, "ocr_api.exe")
	if err != nil {
		return err
	}
	hash, n, err := digest(binary)
	if err != nil || n == 0 {
		return fmt.Errorf("empty or unreadable built server: %v", err)
	}
	manifest := Manifest{SchemaVersion: 1, Platform: "windows/amd64", GoVersion: GoVersion, Files: []File{{Path: "ocr_api.exe", SHA256: hash, Bytes: n}}}
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		source, err := regular(root, file.Source)
		if err != nil {
			return fmt.Errorf("copy source: %w", err)
		}
		destination := filepath.Join(stage, filepath.FromSlash(file.Path))
		if err := os.MkdirAll(filepath.Dir(destination), 0755); err != nil {
			return err
		}
		if err := copyVerified(source, destination, file); err != nil {
			return err
		}
		file.Source = ""
		manifest.Files = append(manifest.Files, file)
	}
	sort.Slice(manifest.Files, func(i, j int) bool { return manifest.Files[i].Path < manifest.Files[j].Path })
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, "manifest.json"), append(data, '\n'), 0644); err != nil {
		return err
	}
	if err := Verify(stage); err != nil {
		return fmt.Errorf("verify staged package: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		return fmt.Errorf("output appeared during build: %s", out)
	}
	return publish(ctx, stage, out, os.Rename)
}

func copyVerified(source, destination string, want File) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != want.Bytes || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want.SHA256) {
		return fmt.Errorf("copied asset changed: %s", want.Path)
	}
	return nil
}

func Verify(root string) error {
	file, err := regular(root, "manifest.json")
	if err != nil {
		return err
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var manifest Manifest
	if err := json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if manifest.SchemaVersion != 1 || manifest.Platform != "windows/amd64" || len(manifest.Files) == 0 {
		return fmt.Errorf("invalid release manifest")
	}
	if err := checkFiles(manifest.Files); err != nil {
		return err
	}
	if err := complete(manifest.Files, func(file File) ([]byte, error) {
		name, err := regular(root, file.Path)
		if err != nil {
			return nil, err
		}
		return os.ReadFile(name)
	}, true); err != nil {
		return err
	}
	for _, entry := range manifest.Files {
		file, err := regular(root, entry.Path)
		if err != nil {
			return err
		}
		hash, n, err := digest(file)
		if err != nil {
			return err
		}
		if n != entry.Bytes || !strings.EqualFold(hash, entry.SHA256) {
			return fmt.Errorf("release checksum/size mismatch: %s", entry.Path)
		}
	}
	return nil
}

func NativeBuild(ctx context.Context, root, target string) error {
	cmd := nativeCommand(ctx, root, target, os.Environ())
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}

func nativeCommand(ctx context.Context, root, target string, env []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-linkmode=internal", "-o", target, "./cmd/server")
	cmd.Dir = root
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if name != "GOOS" && name != "GOARCH" && name != "CGO_ENABLED" && name != "GOFLAGS" && name != "GOTOOLCHAIN" {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=1", "GOFLAGS=", "GOTOOLCHAIN="+GoVersion)
	return cmd
}
