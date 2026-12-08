package document

import (
	"context"
	"errors"
	"image"
	"testing"
)

func TestResourceImageAssemblyObservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	checked := &cancelAfterPDFCheck{Context: ctx, cancel: cancel, at: -1}
	e := validEngine()
	run := e.run
	e.run = func(ctx context.Context, img *image.NRGBA) ([]Line, error) {
		lines, err := run(ctx, img)
		checked.at = checked.checks + 1
		return lines, err
	}
	svc := NewService(e, DefaultLimits())
	defer svc.Close()
	img := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	page, err := svc.recognizeImagePage(checked, img, 1, true)
	if !errors.Is(err, context.Canceled) || page.Page != 0 {
		t.Fatalf("image assembly returned success after cancel: %+v err=%v", page, err)
	}
}
