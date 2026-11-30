package lifecycle

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStopBeforeHostReadyNeverStartsBackend(t *testing.T) {
	life := New(context.Background(), func(context.Context) error { t.Error("started after host stopped"); return nil })
	if err := life.Stop(); err != nil {
		t.Fatal(err)
	}
	life.Start()
}

func TestImmediateBackendFailureIsJoinedWithoutDeadlock(t *testing.T) {
	failure := errors.New("startup failed")
	life := New(context.Background(), func(context.Context) error { return failure })
	life.Start()
	select {
	case <-life.Context().Done():
	case <-time.After(time.Second):
		t.Fatal("startup failure did not cancel host")
	}
	if err := life.Stop(); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}

func TestConcurrentStartupAndStopOnlyRunOnceAndJoin(t *testing.T) {
	var started atomic.Int32
	life := New(context.Background(), func(ctx context.Context) error { started.Add(1); <-ctx.Done(); return nil })
	var workers sync.WaitGroup
	for range 20 {
		workers.Go(func() { life.Start(); _ = life.Stop() })
	}
	workers.Wait()
	if n := started.Load(); n > 1 {
		t.Fatalf("started %d times", n)
	}
	if err := life.Stop(); err != nil {
		t.Fatal(err)
	}
}
