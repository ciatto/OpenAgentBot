package main

import (
	"context"
	"sync"
	"time"
)

type tokenValidationFlight struct {
	done     chan struct{}
	identity humanIdentity
	err      error
}

// Coalesce only simultaneous validations of the exact token. No successful
// result is cached: the next request still checks Ciatto Account and each
// caller separately resolves its durable session before reaching this boundary.
type tokenValidationFlights struct {
	mu      sync.Mutex
	pending map[string]*tokenValidationFlight
}

func (v *tokenValidationFlights) validate(ctx context.Context, token string, check func(context.Context, string) (humanIdentity, error)) (humanIdentity, error) {
	if err := ctx.Err(); err != nil {
		return humanIdentity{}, err
	}
	key := digest(token)
	v.mu.Lock()
	if v.pending == nil {
		v.pending = make(map[string]*tokenValidationFlight)
	}
	f := v.pending[key]
	if f == nil {
		f = &tokenValidationFlight{done: make(chan struct{})}
		v.pending[key] = f
		go func() {
			// A disconnected caller must not cancel validation for other callers;
			// the shared operation is bounded by the original gateway timeout.
			checkCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			identity, err := check(checkCtx, token)
			v.mu.Lock()
			f.identity, f.err = identity, err
			delete(v.pending, key)
			close(f.done)
			v.mu.Unlock()
		}()
	}
	v.mu.Unlock()
	select {
	case <-ctx.Done():
		return humanIdentity{}, ctx.Err()
	case <-f.done:
		return f.identity, f.err
	}
}

func (a *application) validateActorToken(ctx context.Context, token string) (humanIdentity, error) {
	if id, ok := a.verifyLocalOperatorToken(token); ok {
		return id, nil
	}
	return a.tokenValidation.validate(ctx, token, func(ctx context.Context, token string) (humanIdentity, error) {
		return verifyHumanToken(ctx, a.cfg, token)
	})
}
