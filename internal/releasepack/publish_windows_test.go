//go:build windows

package releasepack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestPublishWaitsForVerifiedWindowsDirectoryLock(t *testing.T) {
	parent := t.TempDir()
	stage, out := filepath.Join(parent, "stage"), filepath.Join(parent, "out")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	name, err := syscall.UTF16PtrFromString(stage)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	closeLock := func() { once.Do(func() { _ = syscall.CloseHandle(handle) }) }
	defer closeLock()
	if err := os.Rename(stage, out); err == nil {
		t.Fatal("directory lock did not reproduce denied rename")
	} else if !errors.Is(err, syscall.Errno(5)) && !errors.Is(err, syscall.Errno(32)) {
		t.Fatal(err)
	}
	go func() { time.Sleep(75 * time.Millisecond); closeLock() }()
	if err := publish(context.Background(), stage, out, os.Rename); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
}

func TestPublishPermissionFailureRemainsBoundedAndDoesNotOverwrite(t *testing.T) {
	parent := t.TempDir()
	stage, out := filepath.Join(parent, "stage"), filepath.Join(parent, "out")
	_ = os.Mkdir(stage, 0700)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	calls := 0
	denied := func(string, string) error { calls++; return syscall.Errno(5) }
	if err := publish(ctx, stage, out, denied); err == nil {
		t.Fatal("persistent denied rename succeeded")
	}
	if calls < 2 {
		t.Fatal("transient retry not exercised")
	}
	_ = os.Mkdir(out, 0700)
	_ = os.WriteFile(filepath.Join(out, "keep"), []byte("user"), 0600)
	calls = 0
	if err := publish(context.Background(), stage, out, denied); err == nil || calls != 0 {
		t.Fatal("existing output was touched")
	}
	data, err := os.ReadFile(filepath.Join(out, "keep"))
	if err != nil || string(data) != "user" {
		t.Fatal("existing output changed")
	}
}

func TestPublishPreservesOutputThatAppearsDuringWait(t *testing.T) {
	parent := t.TempDir()
	stage, out := filepath.Join(parent, "stage"), filepath.Join(parent, "out")
	_ = os.Mkdir(stage, 0700)
	calls := 0
	denied := func(string, string) error {
		calls++
		_ = os.Mkdir(out, 0700)
		_ = os.WriteFile(filepath.Join(out, "keep"), []byte("user"), 0600)
		return &os.LinkError{Op: "rename", Old: stage, New: out, Err: syscall.Errno(32)}
	}
	if err := publish(context.Background(), stage, out, denied); err == nil || calls != 1 {
		t.Fatal("appearing destination was not protected")
	}
	data, err := os.ReadFile(filepath.Join(out, "keep"))
	if err != nil || string(data) != "user" {
		t.Fatal("user output changed")
	}
}

func TestPublishCanceledBeforeFirstAttempt(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := publish(ctx, "unused", "unused", func(string, string) error { calls++; return nil })
	if !errors.Is(err, context.Canceled) || calls != 0 {
		t.Fatal("canceled publication started")
	}
}

type delayedPublishContext struct {
	context.Context
	checks int
}

func (c *delayedPublishContext) Err() error {
	c.checks++
	if c.checks == 2 {
		time.Sleep(1100 * time.Millisecond)
	}
	return nil
}
func TestPublishDoesNotStartRetryAfterSchedulingDelay(t *testing.T) {
	parent := t.TempDir()
	stage, out := filepath.Join(parent, "stage"), filepath.Join(parent, "out")
	_ = os.Mkdir(stage, 0700)
	calls := 0
	rename := func(string, string) error {
		calls++
		if calls == 1 {
			return syscall.Errno(32)
		}
		return nil
	}
	err := publish(&delayedPublishContext{Context: context.Background()}, stage, out, rename)
	if err == nil || calls != 1 {
		t.Fatalf("late retry started: calls=%d err=%v", calls, err)
	}
}
