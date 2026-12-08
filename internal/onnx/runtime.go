package onnx

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	ort "github.com/yalue/onnxruntime_go"
)

var environmentMu sync.Mutex
var environmentOwner *Runtime

// Runtime owns the process-wide ORT environment; sessions borrow it.
type Runtime struct {
	mu       sync.Mutex
	sessions int
	closed   bool
}

type Session struct {
	mu     sync.RWMutex
	native *ort.DynamicAdvancedSession
	owner  *Runtime
	closed bool
}

func NewRuntime(library string) (*Runtime, error) {
	environmentMu.Lock()
	defer environmentMu.Unlock()
	if environmentOwner != nil {
		return nil, fmt.Errorf("ONNX Runtime environment already has an owner")
	}
	if library == "" {
		if _, err := os.Stat("onnxruntime.dll"); err == nil {
			library = "onnxruntime.dll"
		}
	}
	if library != "" {
		path, err := filepath.Abs(library)
		if err != nil {
			return nil, err
		}
		ort.SetSharedLibraryPath(path)
	}
	if err := ort.InitializeEnvironment(); err != nil {
		return nil, fmt.Errorf("init onnx runtime: %w (hint: set ORT_LIB_PATH to a 1.25.x onnxruntime.dll)", err)
	}
	r := &Runtime{}
	environmentOwner = r
	return r, nil
}
func (r *Runtime) Info(path string) ([]ort.InputOutputInfo, []ort.InputOutputInfo, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, nil, fmt.Errorf("ONNX Runtime is closed")
	}
	return ort.GetInputOutputInfo(path)
}
func (r *Runtime) NewSession(path string, inputs, outputs []string, options *ort.SessionOptions) (*Session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, fmt.Errorf("ONNX Runtime is closed")
	}
	native, err := ort.NewDynamicAdvancedSession(path, inputs, outputs, options)
	if err != nil {
		return nil, err
	}
	r.sessions++
	return &Session{native: native, owner: r}, nil
}
func (r *Runtime) Close() error {
	environmentMu.Lock()
	defer environmentMu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	if r.sessions != 0 {
		return fmt.Errorf("cannot close ONNX Runtime with %d live sessions", r.sessions)
	}
	if environmentOwner != r {
		return fmt.Errorf("ONNX Runtime owner mismatch")
	}
	if err := ort.DestroyEnvironment(); err != nil {
		return err
	}
	r.closed = true
	environmentOwner = nil
	return nil
}
func (s *Session) Run(inputs, outputs []ort.Value) error {
	return s.RunContext(context.Background(), inputs, outputs)
}
func (s *Session) RunContext(ctx context.Context, inputs, outputs []ort.Value) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed || s.native == nil {
		return fmt.Errorf("ONNX session is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	opts, err := ort.NewRunOptions()
	if err != nil {
		return err
	}
	defer opts.Destroy()
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(finished); _ = opts.Terminate() })
	err = s.native.RunWithOptions(inputs, outputs, opts)
	// A running cancellation callback must finish before its native options are freed.
	if !stop() {
		<-finished
	}
	if cause := ctx.Err(); cause != nil {
		return cause
	}
	return err
}
func (s *Session) Metadata() (*ort.ModelMetadata, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, fmt.Errorf("ONNX session is closed")
	}
	return s.native.GetModelMetadata()
}
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	if err := s.native.Destroy(); err != nil {
		return err
	}
	s.closed = true
	s.owner.mu.Lock()
	s.owner.sessions--
	s.owner.mu.Unlock()
	return nil
}
