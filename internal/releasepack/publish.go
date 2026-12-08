package releasepack

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"syscall"
	"time"
)

func publish(ctx context.Context, stage, out string, rename func(string, string) error) error {
	deadline := time.Now().Add(time.Second)
	var last error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if last != nil && !time.Now().Before(deadline) {
			return fmt.Errorf("publish retry window expired: %w", last)
		}
		if _, err := os.Lstat(out); !os.IsNotExist(err) {
			return fmt.Errorf("output appeared or is inaccessible before publish: %s", out)
		}
		err := rename(stage, out)
		if err == nil {
			return nil
		}
		last = err
		retryable := runtime.GOOS == "windows" && (errors.Is(err, syscall.Errno(5)) || errors.Is(err, syscall.Errno(32)) || errors.Is(err, syscall.Errno(33)))
		if !retryable || !time.Now().Before(deadline) {
			return fmt.Errorf("publish verified package: %w", err)
		}
		// Retry only the same atomic operation under a transient Windows lock.
		// Never change permissions, remove a target, or copy around a denial.
		wait := time.NewTimer(min(25*time.Millisecond, time.Until(deadline)))
		select {
		case <-ctx.Done():
			if !wait.Stop() {
				<-wait.C
			}
			return errors.Join(err, ctx.Err())
		case <-wait.C:
		}
	}
}
