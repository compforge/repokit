//go:build linux || darwin

package git

import (
	"context"
	"errors"
	"os"
	"syscall"
	"time"
)

// AcquireLease serializes cooperating Git lifecycle operations for the caller budget.
func AcquireLease(ctx context.Context, path string) (func(), error) {
	return acquireLease(ctx, path, syscall.LOCK_EX, true)
}

// TryAcquireLease returns immediately if another lifecycle operation holds the lease.
func TryAcquireLease(ctx context.Context, path string) (func(), error) {
	return acquireLease(ctx, path, syscall.LOCK_EX, false)
}

// AcquireSharedLease participates in a file lease alongside other shared holders.
func AcquireSharedLease(ctx context.Context, path string, wait bool) (func(), error) {
	return acquireLease(ctx, path, syscall.LOCK_SH, wait)
}

func acquireLease(ctx context.Context, path string, mode int, wait bool) (func(), error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	return lockFile(ctx, file, mode, wait)
}

// LockDirectory locks the opened directory inode and verifies the path still names it after a wait.
// A nonblocking exclusive request returns a nil release on contention.
func LockDirectory(ctx context.Context, path string, exclusive bool) (func(), error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	release, err := lockFile(ctx, file, mode, !exclusive)
	if exclusive && (errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	held, err := file.Stat()
	if err == nil {
		var live os.FileInfo
		live, err = os.Stat(path)
		if err == nil && (!held.IsDir() || !os.SameFile(held, live)) {
			err = errors.New("checkout directory changed while acquiring lease: " + path)
		}
	}
	if err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func lockFile(ctx context.Context, file *os.File, mode int, wait bool) (func(), error) {
	for {
		if err := ctx.Err(); err != nil {
			_ = file.Close()
			return nil, err
		}
		err := syscall.Flock(int(file.Fd()), mode|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN); _ = file.Close() }, nil
		}
		if !wait || (!errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN)) {
			_ = file.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = file.Close()
			return nil, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}
