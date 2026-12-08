package releasepack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (string, Catalog) {
	t.Helper()
	root := t.TempDir()
	data := []byte("fixed asset")
	sum := sha256.Sum256(data)
	if err := os.WriteFile(filepath.Join(root, "model.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	for source := range Templates {
		path := filepath.Join(root, filepath.FromSlash(source))
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("template"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	files := []File{{Source: "model.bin", Path: "models/model.bin", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}}
	for _, name := range RequiredAssets {
		if name == "tools/poppler/release-distribution.json" {
			continue
		}
		files = append(files, File{Source: "model.bin", Path: name, SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))})
	}
	inventory := []File{{Path: "Library/bin/pdfinfo.exe", SHA256: hex.EncodeToString(sum[:]), Bytes: int64(len(data))}}
	raw, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "inventory.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	ih := sha256.Sum256(raw)
	files = append(files, File{Source: "inventory.json", Path: "tools/poppler/release-distribution.json", SHA256: hex.EncodeToString(ih[:]), Bytes: int64(len(raw))})
	return root, Catalog{SchemaVersion: 1, Platform: "windows/amd64", Files: files}
}

func fakeBuild(_ context.Context, _ string, target string) error {
	return os.WriteFile(target, []byte("test binary"), 0600)
}

func TestBuildCopiesOnlyAllowlistAndManifest(t *testing.T) {
	root, catalog := fixture(t)
	_ = os.WriteFile(filepath.Join(root, "private.env"), []byte("secret"), 0600)
	out := filepath.Join(t.TempDir(), "package space")
	if err := Build(context.Background(), root, out, catalog, fakeBuild); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "private.env")); !os.IsNotExist(err) {
		t.Fatal("private input copied")
	}
	if err := Verify(out); err != nil {
		t.Fatal(err)
	}
	var manifest Manifest
	raw, err := os.ReadFile(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Platform != "windows/amd64" || len(manifest.Files) != len(Templates)+len(catalog.Files)+1 {
		t.Fatalf("manifest %+v", manifest)
	}
	if err := os.WriteFile(filepath.Join(out, "models/model.bin"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := Verify(out); err == nil {
		t.Fatal("corrupt resource accepted")
	}
}

func TestBuildAndVerifyRejectOmittedRequiredComponents(t *testing.T) {
	for _, required := range RequiredAssets {
		t.Run(required, func(t *testing.T) {
			root, catalog := fixture(t)
			out := filepath.Join(t.TempDir(), "out")
			if err := Build(context.Background(), root, out, catalog, fakeBuild); err != nil {
				t.Fatal(err)
			}
			var manifest Manifest
			data, err := os.ReadFile(filepath.Join(out, "manifest.json"))
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				t.Fatal(err)
			}
			var kept []File
			for _, file := range manifest.Files {
				if file.Path != required {
					kept = append(kept, file)
				}
			}
			manifest.Files = kept
			data, _ = json.Marshal(manifest)
			_ = os.WriteFile(filepath.Join(out, "manifest.json"), data, 0600)
			if err := Verify(out); err == nil {
				t.Fatal("incomplete manifest verified")
			}
			kept = nil
			for _, file := range catalog.Files {
				if file.Path != required {
					kept = append(kept, file)
				}
			}
			catalog.Files = kept
			if err := Build(context.Background(), root, filepath.Join(t.TempDir(), "out"), catalog, fakeBuild); err == nil {
				t.Fatal("incomplete catalog published")
			}
		})
	}
}

func TestBuildRejectsOmittedPDFDependencyFromInventory(t *testing.T) {
	root, catalog := fixture(t)
	inv := []File{{Path: "Library/bin/required.dll", SHA256: strings.Repeat("a", 64), Bytes: 1}}
	data, _ := json.Marshal(inv)
	_ = os.WriteFile(filepath.Join(root, "inventory.json"), data, 0600)
	sum := sha256.Sum256(data)
	for i := range catalog.Files {
		if catalog.Files[i].Path == "tools/poppler/release-distribution.json" {
			catalog.Files[i].SHA256 = hex.EncodeToString(sum[:])
			catalog.Files[i].Bytes = int64(len(data))
		}
	}
	if err := Build(context.Background(), root, filepath.Join(t.TempDir(), "out"), catalog, fakeBuild); err == nil {
		t.Fatal("missing PDF dependency accepted")
	}
}

func TestBuildRequiresAppLocalVCRuntime(t *testing.T) {
	for _, name := range []string{"msvcp140.dll", "msvcp140_1.dll", "vcruntime140.dll", "vcruntime140_1.dll"} {
		root, catalog := fixture(t)
		var files []File
		for _, file := range catalog.Files {
			if file.Path != name {
				files = append(files, file)
			}
		}
		catalog.Files = files
		if err := Build(context.Background(), root, filepath.Join(t.TempDir(), "out"), catalog, fakeBuild); err == nil {
			t.Fatalf("missing app-local runtime accepted: %s", name)
		}
	}
}

func TestBuildPreservesEmptyUpstreamNotice(t *testing.T) {
	root, catalog := fixture(t)
	if err := os.WriteFile(filepath.Join(root, "empty.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(nil)
	catalog.Files = append(catalog.Files, File{Source: "empty.txt", Path: "licenses/empty.txt", SHA256: hex.EncodeToString(sum[:]), Bytes: 0})
	if err := Build(context.Background(), root, filepath.Join(t.TempDir(), "out"), catalog, fakeBuild); err != nil {
		t.Fatal(err)
	}
}

func TestNativeBuildPinsCompilerAndOverridesHostFlags(t *testing.T) {
	cmd := nativeCommand(context.Background(), "root", "target", []string{"GOTOOLCHAIN=local", "GOOS=linux", "GOARCH=386", "CGO_ENABLED=0", "GOFLAGS=-race", "PATH=kept"})
	if cmd.Path == "" || cmd.Dir != "root" {
		t.Fatalf("command %+v", cmd)
	}
	settings := map[string]string{}
	for _, item := range cmd.Env {
		key, value, _ := strings.Cut(item, "=")
		settings[key] = value
	}
	if settings["GOTOOLCHAIN"] != "go1.25.0" || settings["GOOS"] != "windows" || settings["GOARCH"] != "amd64" || settings["CGO_ENABLED"] != "1" || settings["GOFLAGS"] != "" || settings["PATH"] != "kept" {
		t.Fatalf("unpinned build: %v", settings)
	}
	if !strings.Contains(strings.Join(cmd.Args, " "), "-trimpath") {
		t.Fatal("source paths not trimmed")
	}
}

func TestBuildFailsClosed(t *testing.T) {
	for _, kind := range []string{"missing", "checksum", "build", "copy", "template", "existing"} {
		t.Run(kind, func(t *testing.T) {
			root, catalog := fixture(t)
			outParent := t.TempDir()
			out := filepath.Join(outParent, "package")
			build := fakeBuild
			switch kind {
			case "missing":
				_ = os.Remove(filepath.Join(root, "model.bin"))
			case "checksum":
				catalog.Files[0].SHA256 = strings.Repeat("0", 64)
			case "build":
				build = func(context.Context, string, string) error { return errors.New("compiler failed") }
			case "copy":
				build = func(ctx context.Context, root, target string) error {
					_ = os.Remove(filepath.Join(root, "model.bin"))
					return fakeBuild(ctx, root, target)
				}
			case "template":
				for source := range Templates {
					_ = os.Remove(filepath.Join(root, filepath.FromSlash(source)))
					break
				}
			case "existing":
				_ = os.Mkdir(out, 0700)
				_ = os.WriteFile(filepath.Join(out, "keep"), []byte("user"), 0600)
			}
			if err := Build(context.Background(), root, out, catalog, build); err == nil {
				t.Fatal("failed build reported success")
			}
			entries, err := os.ReadDir(outParent)
			if err != nil {
				t.Fatal(err)
			}
			if kind == "existing" {
				data, err := os.ReadFile(filepath.Join(out, "keep"))
				if err != nil || string(data) != "user" {
					t.Fatal("existing output changed")
				}
				if len(entries) != 1 {
					t.Fatalf("stage leaked %v", entries)
				}
			} else if len(entries) != 0 {
				t.Fatalf("partial output leaked %v", entries)
			}
		})
	}
}

func TestCatalogRejectsUnsafeOrAmbiguousPaths(t *testing.T) {
	for _, bad := range []string{"../escape", "C:/absolute", "/root", "a/../../b", "a\\b", "a:stream", "a/CON.txt", "a/name.", "a/name ", "manifest.json", "ocr_api.exe"} {
		t.Run(bad, func(t *testing.T) {
			root, catalog := fixture(t)
			catalog.Files[0].Path = bad
			if err := Build(context.Background(), root, filepath.Join(t.TempDir(), "out"), catalog, fakeBuild); err == nil {
				t.Fatalf("unsafe path accepted: %q", bad)
			}
		})
	}
	for _, other := range []string{"MODELS/model.bin", "models/model.bin/sub"} {
		root, catalog := fixture(t)
		item := catalog.Files[0]
		item.Path = other
		catalog.Files = append(catalog.Files, item)
		if err := Build(context.Background(), root, filepath.Join(t.TempDir(), "out"), catalog, fakeBuild); err == nil {
			t.Fatalf("ambiguous path accepted %q", other)
		}
	}
}

func TestBuildRejectsSourceSymlinkAndInputOutputOverlap(t *testing.T) {
	root, catalog := fixture(t)
	if err := Build(context.Background(), root, filepath.Join(root, "models"), catalog, fakeBuild); err == nil {
		t.Fatal("output in source accepted")
	}
	if err := os.Symlink(filepath.Join(root, "model.bin"), filepath.Join(root, "link.bin")); err != nil {
		t.Logf("symlink privilege unavailable: %v", err)
		return
	}
	catalog.Files[0].Source = "link.bin"
	if err := Build(context.Background(), root, filepath.Join(t.TempDir(), "out"), catalog, fakeBuild); err == nil {
		t.Fatal("source symlink accepted")
	}
}
