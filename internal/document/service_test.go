package document

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"sync/atomic"
	"testing"
	"time"
)

type testEngine struct {
	calls  atomic.Int32
	closed atomic.Bool
	run    func(context.Context, *image.NRGBA) ([]Line, error)
}

func (e *testEngine) Recognize(ctx context.Context, img *image.NRGBA) ([]Line, error) {
	e.calls.Add(1)
	return e.run(ctx, img)
}
func (e *testEngine) Close() error { e.closed.Store(true); return nil }
func imageInput(t *testing.T, white bool) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	for y := 0; y < 30; y++ {
		for x := 0; x < 40; x++ {
			img.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 255})
		}
	}
	if !white {
		img.SetNRGBA(10, 10, color.NRGBA{0, 0, 0, 255})
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}
func validEngine() *testEngine {
	return &testEngine{run: func(context.Context, *image.NRGBA) ([]Line, error) {
		score := .95
		box := Box{{1, 1}, {20, 1}, {20, 15}, {1, 15}}
		return []Line{{Text: "Hello world 中文", Box: &box, Score: &score}}, nil
	}}
}

func TestServiceUnavailableAndAdmission(t *testing.T) {
	s := NewService(nil, DefaultLimits())
	if s.Ready() {
		t.Fatal("nil engine ready")
	}
	if _, err := s.Acquire(context.Background()); KindOf(err) != Unavailable {
		t.Fatalf("disabled: %v", err)
	}
	s = NewService(validEngine(), DefaultLimits())
	defer s.Close()
	job, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Acquire(context.Background()); KindOf(err) != Busy {
		t.Fatalf("expected immediate busy: %v", err)
	}
	job.Close()
	job.Close()
	j2, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	j2.Close()
}
func TestServiceTimeoutIncludesUploadAndRecoversSlot(t *testing.T) {
	l := DefaultLimits()
	l.Timeout = 30 * time.Millisecond
	s := NewService(validEngine(), l)
	defer s.Close()
	j, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	<-j.Context().Done()
	if _, err = j.Parse(Request{Data: imageInput(t, false)}); KindOf(err) != Timeout {
		t.Fatalf("expired upload: %v", err)
	}
	j.Close()
	if j2, err := s.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	} else {
		j2.Close()
	}
}
func TestServiceResultAndBoxes(t *testing.T) {
	e := validEngine()
	s := NewService(e, DefaultLimits())
	defer s.Close()
	for _, boxes := range []bool{false, true} {
		r, err := s.Parse(context.Background(), Request{Data: imageInput(t, false), ReturnBoxes: boxes})
		if err != nil {
			t.Fatal(err)
		}
		if r.PageCount != 1 || r.Pages[0].Width != 40 || r.Pages[0].Height != 30 || r.Text != "Hello world 中文" || r.Markdown != "## Page 1\n\nHello world 中文" || len(r.Pages[0].Lines) != 1 {
			t.Fatalf("bad result: %+v", r)
		}
		data, _ := json.Marshal(r)
		if bytes.Contains(data, []byte(`"box"`)) != boxes {
			t.Fatalf("box field: %s", data)
		}
		if r.Pages[0].Lines[0].Score == nil || *r.Pages[0].Lines[0].Score != .95 {
			t.Fatal("score lost")
		}
	}
}
func TestServiceBlankAndNoTextAreDistinct(t *testing.T) {
	e := &testEngine{run: func(context.Context, *image.NRGBA) ([]Line, error) { return nil, nil }}
	s := NewService(e, DefaultLimits())
	defer s.Close()
	r, err := s.Parse(context.Background(), Request{Data: imageInput(t, true)})
	if err != nil || len(r.Pages[0].Lines) != 0 || r.Text != "" || e.calls.Load() != 0 {
		t.Fatalf("blank: %+v %v", r, err)
	}
	if _, err = s.Parse(context.Background(), Request{Data: imageInput(t, false)}); KindOf(err) != Unprocessable {
		t.Fatalf("nonblank no text: %v", err)
	}
}
func TestServiceCloseWaitsAndRejectsNewWork(t *testing.T) {
	e := validEngine()
	s := NewService(e, DefaultLimits())
	j, err := s.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	limit := time.After(time.Second)
	for s.Ready() {
		select {
		case <-limit:
			t.Fatal("not closing")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if e.closed.Load() {
		t.Fatal("engine destroyed during active job")
	}
	j.Close()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if !e.closed.Load() {
		t.Fatal("engine not closed")
	}
	if _, err = s.Acquire(context.Background()); KindOf(err) != Unavailable {
		t.Fatal(err)
	}
}
func TestServiceValidation(t *testing.T) {
	s := NewService(validEngine(), DefaultLimits())
	defer s.Close()
	for _, r := range []Request{{Data: []byte("%PDF-1.7\n")}, {Data: []byte("GIF89a")}, {Data: imageInput(t, false), OCRMode: "unknown"}, {Data: imageInput(t, false), MaxPages: 21}} {
		_, err := s.Parse(context.Background(), r)
		if err == nil {
			t.Fatal("invalid input accepted")
		}
	}
}
