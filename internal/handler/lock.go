package handler

import (
	"context"
	"fmt"
	"sync"
)

// grantLocks serializes concurrent events for the same grant within this process.
type grantLocks struct {
	mu    sync.Mutex
	locks map[string]*grantLock
}

type grantLock struct {
	held chan struct{}
	refs int
}

func (g *grantLocks) acquire(ctx context.Context, key string) (release func(), err error) {
	g.mu.Lock()
	if g.locks == nil {
		g.locks = make(map[string]*grantLock)
	}
	l, ok := g.locks[key]
	if !ok {
		l = &grantLock{held: make(chan struct{}, 1)}
		g.locks[key] = l
	}
	l.refs++
	g.mu.Unlock()

	unref := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		l.refs--
		if l.refs == 0 {
			delete(g.locks, key)
		}
	}

	select {
	case l.held <- struct{}{}:
		return func() {
			<-l.held
			unref()
		}, nil
	case <-ctx.Done():
		unref()
		return nil, fmt.Errorf("waiting for in-flight work on grant %s: %w", key, ctx.Err())
	}
}
