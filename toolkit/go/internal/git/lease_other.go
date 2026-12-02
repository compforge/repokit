//go:build !linux && !darwin

package git

import (
	"context"
	"errors"
)

func AcquireLease(context.Context, string) (func(), error) {
	return nil, errors.New("Git lifecycle operations require POSIX file locking")
}

func AcquireSharedLease(ctx context.Context, path string, wait bool) (func(), error) {
	return AcquireLease(ctx, path)
}

func TryAcquireLease(ctx context.Context, path string) (func(), error) {
	return AcquireLease(ctx, path)
}

func LockDirectory(_ context.Context, _ string, exclusive bool) (func(), error) {
	if !exclusive {
		// RepoKit reclamation cannot run on this platform.
		return func() {}, nil
	}
	return nil, errors.ErrUnsupported
}
