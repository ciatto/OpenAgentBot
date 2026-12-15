package main

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Notifications are only wake-ups. The database remains authoritative for
// replay, including events emitted by another worker/process and reconnects.
type eventSubscription struct{ wake chan struct{} }

func (s *eventSubscription) notify() {
	select {
	case s.wake <- struct{}{}:
	default: // A pending wake covers all committed events, even for slow clients.
	}
}

type workspaceEventStream struct {
	ready       chan struct{}
	initialErr  error
	cancel      context.CancelFunc
	subscribers map[*eventSubscription]struct{}
}

type eventDispatcher struct {
	mu       sync.Mutex
	streams  map[string]*workspaceEventStream
	interval time.Duration
}

type eventCursorReader func(context.Context, string) (int64, error)

func (d *eventDispatcher) subscribe(ctx context.Context, workspace string, latest eventCursorReader) (*eventSubscription, func(), error) {
	d.mu.Lock()
	if d.streams == nil {
		d.streams = make(map[string]*workspaceEventStream)
	}
	stream := d.streams[workspace]
	sub := &eventSubscription{wake: make(chan struct{}, 1)}
	if stream == nil {
		pollCtx, cancel := context.WithCancel(context.Background())
		stream = &workspaceEventStream{ready: make(chan struct{}), cancel: cancel, subscribers: make(map[*eventSubscription]struct{})}
		d.streams[workspace] = stream
		interval := d.interval
		if interval <= 0 {
			interval = time.Second
		}
		go d.poll(pollCtx, workspace, stream, interval, latest)
	}
	stream.subscribers[sub] = struct{}{}
	d.mu.Unlock()
	var once sync.Once
	release := func() {
		once.Do(func() {
			d.mu.Lock()
			defer d.mu.Unlock()
			delete(stream.subscribers, sub)
			if len(stream.subscribers) == 0 && d.streams[workspace] == stream {
				delete(d.streams, workspace)
				stream.cancel()
			}
		})
	}
	select {
	case <-ctx.Done():
		release()
		return nil, nil, ctx.Err()
	case <-stream.ready:
		if stream.initialErr != nil {
			release()
			return nil, nil, stream.initialErr
		}
		return sub, release, nil
	}
}

func (d *eventDispatcher) poll(ctx context.Context, workspace string, stream *workspaceEventStream, interval time.Duration, latest eventCursorReader) {
	read := func() (int64, error) {
		queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		return latest(queryCtx, workspace)
	}
	cursor, err := read()
	stream.initialErr = err
	close(stream.ready) // The initial boundary is established before client replay.
	if err != nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			next, queryErr := read()
			if queryErr == nil && next == cursor {
				continue
			}
			if queryErr == nil {
				cursor = next
			}
			d.mu.Lock()
			for sub := range stream.subscribers {
				sub.notify()
			}
			d.mu.Unlock()
		}
	}
}

func (d *eventDispatcher) notify(workspace string) {
	if d == nil || workspace == "" {
		return
	}
	d.mu.Lock()
	stream := d.streams[workspace]
	if stream != nil {
		for sub := range stream.subscribers {
			sub.notify()
		}
	}
	d.mu.Unlock()
}

func (a *application) workspaceEventCursor(ctx context.Context, workspace string) (int64, error) {
	var cursor int64
	err := a.db.pool.QueryRow(ctx, "SELECT COALESCE(max(seq),0) FROM bot_events WHERE workspace_id=$1", workspace).Scan(&cursor)
	return cursor, err
}

func (a *application) replayWorkspaceEvents(ctx context.Context, w http.ResponseWriter, f http.Flusher, workspace string, after int64) (int64, bool, error) {
	rows, err := a.db.pool.Query(ctx, "SELECT seq,event_type,data FROM bot_events WHERE workspace_id=$1 AND seq>$2 ORDER BY seq LIMIT 100", workspace, after)
	if err != nil {
		return after, false, err
	}
	defer rows.Close()
	type event struct {
		seq  int64
		kind string
		data []byte
	}
	events := make([]event, 0, 100)
	for rows.Next() {
		var next event
		if err = rows.Scan(&next.seq, &next.kind, &next.data); err != nil {
			return after, false, err
		}
		events = append(events, next)
	}
	if err = rows.Err(); err != nil {
		return after, false, err
	}
	rows.Close() // Slow sockets must not hold a connection from the DB pool.
	for _, next := range events {
		if _, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", next.seq, next.kind, next.data); err != nil {
			return after, false, err
		}
		after = next.seq
	}
	f.Flush()
	return after, len(events) == 100, nil
}
