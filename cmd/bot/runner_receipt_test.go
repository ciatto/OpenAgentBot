package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func TestRunnerReceiptScope(t *testing.T) {
	h := newRunnerHub()
	own := runnerAuth{RunnerID: "r", WorkspaceID: "w"}
	for _, id := range []string{"job_a", "nano_a", "train_a"} {
		p := &runnerPendingJob{runnerID: "r", workspace: "w"}
		h.jobs[id] = p
		b := runner.JobEventBatch{JobID: id, Done: true}
		for _, auth := range []runnerAuth{{RunnerID: "x", WorkspaceID: "w"}, {RunnerID: "r", WorkspaceID: "x"}} {
			if _, ok := h.receipt(auth, b); ok || h.jobs[id] != p {
				t.Fatal("foreign receipt changed job", id)
			}
		}
		b.Done = false
		_, ok := h.receipt(own, b)
		if ok == (id == "nano_a") || h.jobs[id] != p {
			t.Fatal("intermediate receipt", id)
		}
		b.Done = true
		if got, ok := h.receipt(own, b); !ok || got != p || h.jobs[id] != nil {
			t.Fatal("terminal receipt", id)
		}
		if got, ok := h.receipt(own, b); got != nil || ok && id == "nano_a" {
			t.Fatal("duplicate delivery", id)
		}
	}
}

func TestNanoDispatchCancellation(t *testing.T) {
	for _, mode := range []string{"cancel", "reconnect", "foreign", "full", "completed"} {
		t.Run(mode, func(t *testing.T) {
			h := newRunnerHub()
			c := &runnerStreamConn{runnerID: "r", workspace: "w", jobs: make(chan runner.JobAssignment, 1)}
			h.streams["r"] = c
			j := runner.JobAssignment{JobID: "nano_x", Kind: "nano_train", WorkspaceID: "w"}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			finished := make(chan error, 1)
			go func() { _, e := h.dispatch(ctx, "r", j, nil); finished <- e }()
			select {
			case <-c.jobs:
			case <-ctx.Done():
				t.Fatal("not dispatched")
			}
			if !h.nanoPending(c, j) {
				t.Fatal("missing active assignment")
			}
			if _, e := h.dispatch(ctx, "r", j, nil); e == nil {
				t.Fatal("duplicate dispatch")
			}
			current := c
			switch mode {
			case "full":
				c.jobs <- runner.JobAssignment{JobID: "occupied"}
			case "foreign", "reconnect":
				current = &runnerStreamConn{runnerID: "r", workspace: "w", jobs: make(chan runner.JobAssignment, 1)}
				if mode == "foreign" {
					current.workspace = "other"
				}
				h.mu.Lock()
				h.streams["r"] = current
				h.mu.Unlock()
				if h.nanoPending(c, j) {
					t.Fatal("superseded stream still active")
				}
			case "completed":
				b := runner.JobEventBatch{JobID: j.JobID, Done: true}
				p, ok := h.receipt(runnerAuth{RunnerID: "r", WorkspaceID: "w"}, b)
				if !ok {
					t.Fatal("receipt denied")
				}
				p.done <- b
			}
			if mode != "completed" {
				cancel()
			}
			select {
			case e := <-finished:
				if mode == "completed" && e != nil || mode != "completed" && !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
			case <-time.After(time.Second):
				t.Fatal("blocked cleanup")
			}
			if h.nanoPending(c, j) || len(h.jobs) != 0 {
				t.Fatal("stale assignment")
			}
			switch mode {
			case "cancel", "reconnect":
				select {
				case msg := <-current.jobs:
					if msg.Kind != "training_cancel" || msg.Text != j.JobID || msg.WorkspaceID != j.WorkspaceID || msg.JobID == j.JobID {
						t.Fatal("wrong cancellation", msg)
					}
				default:
					t.Fatal("missing cancellation")
				}
			case "full":
				if (<-c.jobs).JobID != "occupied" {
					t.Fatal("lost queued job")
				}
			default:
				if len(current.jobs) != 0 {
					t.Fatal("unexpected cancellation")
				}
			}
		})
	}
}

func TestRunnerRejectsForeignOrExpiredDispatch(t *testing.T) {
	h := newRunnerHub()
	c := &runnerStreamConn{runnerID: "r", workspace: "w", jobs: make(chan runner.JobAssignment, 1)}
	h.streams["r"] = c
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	j := runner.JobAssignment{JobID: "job_xyz", Kind: "run_turn", WorkspaceID: "other"}
	if _, err := h.dispatch(ctx, "r", j, nil); err == nil {
		t.Fatal("foreign workspace")
	}
	cancel()
	j.WorkspaceID = "w"
	if _, err := h.dispatch(ctx, "r", j, nil); !errors.Is(err, context.Canceled) {
		t.Fatal("expired", err)
	}
	if len(c.jobs) != 0 || len(h.jobs) != 0 {
		t.Fatal("delivered rejected assignment")
	}
}
