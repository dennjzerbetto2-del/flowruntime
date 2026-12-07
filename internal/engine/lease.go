package engine

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/flowruntime/flowruntime/internal/ir"
)

const defaultExecutionLeaseDuration = 30 * time.Second

var (
	ErrExecutionLeaseHeld        = errors.New("execution lease is held by another worker")
	ErrExecutionLeaseLost        = errors.New("execution lease was lost")
	ErrExecutionAlreadyCompleted = errors.New("execution is already completed")
)

// ExecutionLease is a time-limited ownership claim. Token is monotonically
// increasing per execution and acts as a fencing token for stale workers.
type ExecutionLease struct {
	ExecutionID string
	Owner       string
	Token       int64
	ExpiresAt   time.Time
}

// CoordinatedExecutionStore extends ExecutionStore with atomic ownership and
// fencing. Distributed workers must use this interface rather than plain Save.
type CoordinatedExecutionStore interface {
	ExecutionStore
	CreateAndClaim(context.Context, ExecutionRecord, string, time.Duration) (*ExecutionLease, error)
	Claim(context.Context, string, string, time.Duration) (ExecutionLease, error)
	Renew(context.Context, ExecutionLease, time.Duration) (ExecutionLease, error)
	Release(context.Context, ExecutionLease) error
	SaveWithLease(context.Context, ExecutionRecord, ExecutionLease) error
}

func newWorkerID() (string, error) {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return "worker-" + hex.EncodeToString(value[:]), nil
}

func (e *Engine) startLease(parent context.Context, store CoordinatedExecutionStore, lease ExecutionLease) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	stop := make(chan struct{})
	done := make(chan struct{})
	interval := e.leaseDuration / 3
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				renewCtx, renewCancel := context.WithTimeout(context.Background(), interval)
				_, err := store.Renew(renewCtx, lease, e.leaseDuration)
				renewCancel()
				if err != nil {
					cancel(fmt.Errorf("%w: %v", ErrExecutionLeaseLost, err))
					return
				}
			}
		}
	}()
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(stop)
			cancel(context.Canceled)
			<-done
			releaseCtx, releaseCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer releaseCancel()
			_ = store.Release(releaseCtx, lease)
		})
	}
	return ctx, release
}

// RunRecoveryWorker periodically scans and resumes recoverable executions.
// Individual execution failures are reported to onResult and do not stop the
// worker; store/list failures are returned so a supervisor can restart it.
func (e *Engine) RunRecoveryWorker(ctx context.Context, workflows map[string]ir.Workflow, interval time.Duration, onResult func(RecoveryResult)) error {
	if interval <= 0 {
		return fmt.Errorf("recovery worker interval must be positive")
	}
	run := func() error {
		results, err := e.Recover(ctx, workflows)
		if err != nil {
			return err
		}
		if onResult != nil {
			for _, result := range results {
				onResult(result)
			}
		}
		return nil
	}
	if err := run(); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if err := run(); err != nil {
				if errors.Is(err, context.Canceled) && ctx.Err() != nil {
					return ctx.Err()
				}
				return err
			}
		}
	}
}
