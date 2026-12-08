package onnx

import (
	"context"
	"path/filepath"
	"testing"
)

func TestRuntimeRejectsCloseWithActiveSession(t *testing.T) {
	r := &Runtime{sessions: 1}
	if err := r.Close(); err == nil {
		t.Fatal("closed environment with live session")
	}
}
func TestRuntimeMissingDLLFails(t *testing.T) {
	r, err := NewRuntime(filepath.Join(t.TempDir(), "missing-onnxruntime.dll"))
	if err == nil {
		if r != nil {
			_ = r.Close()
		}
		t.Fatal("missing DLL initialized")
	}
}
func TestClosedRuntimeAndSessionRejectWork(t *testing.T) {
	r := &Runtime{closed: true}
	if _, err := r.NewSession("missing.onnx", []string{"x"}, []string{"out"}, nil); err == nil {
		t.Fatal("closed owner accepted session")
	}
	s := &Session{closed: true}
	if err := s.RunContext(context.Background(), nil, nil); err == nil {
		t.Fatal("closed session accepted run")
	}
}
