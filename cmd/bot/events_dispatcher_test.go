package main

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

func TestEventDispatcherSharesWorkspacePollerAndReleasesIt(t *testing.T) {
	var reads atomic.Int32
	var cursor atomic.Int64
	d := eventDispatcher{interval: time.Hour}
	latest := func(context.Context, string) (int64, error) {
		reads.Add(1)
		return cursor.Load(), nil
	}
	one, releaseOne, err := d.subscribe(context.Background(), "workspace", latest)
	if err != nil {
		t.Fatal(err)
	}
	two, releaseTwo, err := d.subscribe(context.Background(), "workspace", latest)
	if err != nil {
		t.Fatal(err)
	}
	if one == two || reads.Load() != 1 {
		t.Fatalf("subscriptions do not share one initial read: reads=%d", reads.Load())
	}
	d.mu.Lock()
	if len(d.streams) != 1 || len(d.streams["workspace"].subscribers) != 2 {
		t.Fatal("expected one workspace dispatcher with two subscribers")
	}
	d.mu.Unlock()
	releaseOne()
	releaseOne() // release is safe on cancellation and handler teardown.
	d.mu.Lock()
	remaining := len(d.streams)
	d.mu.Unlock()
	if remaining != 1 {
		t.Fatal("remaining subscriber lost its dispatcher")
	}
	releaseTwo()
	d.mu.Lock()
	remaining = len(d.streams)
	d.mu.Unlock()
	if remaining != 0 {
		t.Fatal("idle dispatcher leaked")
	}
}

func TestEventDispatcherWakesAllClientsAndCoalescesSlowClient(t *testing.T) {
	var cursor atomic.Int64
	d := eventDispatcher{interval: 10 * time.Millisecond}
	latest := func(context.Context, string) (int64, error) { return cursor.Load(), nil }
	one, releaseOne, err := d.subscribe(context.Background(), "workspace", latest)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseOne()
	two, releaseTwo, err := d.subscribe(context.Background(), "workspace", latest)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseTwo()
	cursor.Store(5)
	for _, sub := range []*eventSubscription{one, two} {
		select {
		case <-sub.wake:
		case <-time.After(time.Second):
			t.Fatal("committed event did not wake subscriber")
		}
	}
	one.notify()
	one.notify()
	if len(one.wake) != 1 {
		t.Fatal("slow client notification was not coalesced")
	}
}

func TestEventDispatcherFailsClosedOnInitialRead(t *testing.T) {
	d := eventDispatcher{}
	want := errors.New("database unavailable")
	_, _, err := d.subscribe(context.Background(), "workspace", func(context.Context, string) (int64, error) { return 0, want })
	if !errors.Is(err, want) || len(d.streams) != 0 {
		t.Fatalf("initial failure=%v leaked dispatchers=%d", err, len(d.streams))
	}
}
