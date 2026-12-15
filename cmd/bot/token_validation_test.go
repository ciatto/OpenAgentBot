package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestTokenValidationCoalescesOnlyInflightAndPreservesRevocation(t *testing.T) {
	v := tokenValidationFlights{}
	started, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	first := make(chan error, 1)
	check := func(ctx context.Context, token string) (humanIdentity, error) {
		if calls.Add(1) == 1 {
			close(started)
			select {
			case <-release:
				return humanIdentity{Subject: "usr_a"}, nil
			case <-ctx.Done():
				return humanIdentity{}, ctx.Err()
			}
		}
		return humanIdentity{}, errors.New("revoked")
	}
	go func() {
		id, err := v.validate(context.Background(), "token", check)
		if err == nil && id.Subject != "usr_a" {
			err = errors.New("identity not shared with the waiting caller")
		}
		first <- err
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := v.validate(ctx, "token", check); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("caller cancellation was ignored: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatal("simultaneous token validation was not coalesced")
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("one canceled waiter canceled other callers: %v", err)
	}
	if _, err := v.validate(context.Background(), "token", check); err == nil || calls.Load() != 2 {
		t.Fatalf("prior success bypassed a subsequent revocation: %v calls=%d", err, calls.Load())
	}
}

func TestTokenValidationNeverSharesDifferentTokens(t *testing.T) {
	v := tokenValidationFlights{}
	started, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := v.validate(context.Background(), "allowed", func(context.Context, string) (humanIdentity, error) {
			close(started)
			<-release
			return humanIdentity{Subject: "usr_allowed"}, nil
		})
		done <- err
	}()
	<-started
	denied := errors.New("unauthorized")
	id, err := v.validate(context.Background(), "denied", func(context.Context, string) (humanIdentity, error) { return humanIdentity{}, denied })
	if !errors.Is(err, denied) || id.Subject != "" {
		t.Fatalf("different token inherited authorization: %v %+v", err, id)
	}
	close(release)
	<-done
}
