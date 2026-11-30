// Package lifecycle joins a target worker to a host window without importing
// a GUI toolkit, so startup and shutdown races can be verified headlessly.
package lifecycle

import (
	"context"
	"errors"
	"sync"
)

type Lifetime struct {
	ctx              context.Context
	cancel           context.CancelFunc
	run              func(context.Context) error
	mu               sync.Mutex
	started, stopped bool
	done             chan struct{}
	err              error
}

func New(ctx context.Context, run func(context.Context) error) *Lifetime {
	ctx, cancel := context.WithCancel(ctx)
	return &Lifetime{ctx: ctx, cancel: cancel, run: run, done: make(chan struct{})}
}

func (l *Lifetime) Context() context.Context { return l.ctx }

// Start is called only after the host reports its event loop ready. A Stop
// before readiness permanently prevents startup; repeated events are harmless.
func (l *Lifetime) Start() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.started || l.stopped || l.ctx.Err() != nil || l.run == nil {
		return
	}
	l.started = true
	go func() {
		err := l.run(l.ctx)
		if errors.Is(err, context.Canceled) && l.ctx.Err() != nil {
			err = nil
		}
		l.mu.Lock()
		l.err = err
		l.mu.Unlock()
		close(l.done)
		l.cancel()
	}()
}

func (l *Lifetime) Stop() error {
	l.mu.Lock()
	l.stopped = true
	started := l.started
	l.cancel()
	l.mu.Unlock()
	if started {
		<-l.done
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}
