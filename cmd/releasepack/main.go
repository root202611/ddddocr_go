package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ocr_api/internal/releasepack"
)

func main() {
	root := flag.String("root", ".", "repository root")
	out := flag.String("out", "", "new package directory (must not exist)")
	flag.Parse()
	if err := run(*root, *out); err != nil {
		fmt.Fprintln(os.Stderr, "[ERROR]", err)
		os.Exit(1)
	}
}

func run(root, out string) error {
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if out == "" {
		out = filepath.Join(root, "release", "ocr-api-windows-amd64-"+time.Now().Format("20060102-150405.000"))
	}
	catalog, err := releasepack.Load(root, "scripts/release/assets.json")
	if err != nil {
		return err
	}
	if err := releasepack.Build(context.Background(), root, out, catalog, releasepack.NativeBuild); err != nil {
		return err
	}
	absolute, err := filepath.Abs(out)
	if err != nil {
		return err
	}
	fmt.Printf("[OK] verified Windows package\nRELEASE_DIR=%s\n", absolute)
	return nil
}
