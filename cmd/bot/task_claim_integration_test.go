package main

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func TestClaimWorkspaceTaskEnforcesConcurrencyAcrossClaimers(t *testing.T) {
	for _, initialRunning := range []int{0, 1, 2} {
		t.Run(fmt.Sprintf("initial_running_%d", initialRunning), func(t *testing.T) {
			a := testDB(t)
			ctx := context.Background()
			who := testActor(t, a)
			bot, err := a.saveBot(ctx, who, Bot{Name: "Worker", Nickname: "worker", Role: "Test"})
			if err != nil {
				t.Fatal(err)
			}

			var ids []string
			for i := 0; i < 6; i++ {
				created, err := a.enqueue(
					ctx, who, "ciatto", "queued job", "", []Bot{bot},
					fmt.Sprintf("claim-serialization-key-%02d-%d", initialRunning, i),
					"", 0, false,
				)
				if err != nil {
					t.Fatal(err)
				}
				ids = append(ids, created[0])
			}
			for i := 0; i < initialRunning; i++ {
				if _, err := a.db.pool.Exec(ctx,
					"UPDATE bot_tasks SET status='running',lease_until=now()+interval '45 seconds' WHERE id=$1",
					ids[i],
				); err != nil {
					t.Fatal(err)
				}
			}

			const claimers = 8
			start := make(chan struct{})
			var wg sync.WaitGroup
			var mu sync.Mutex
			claimed := 0
			var claimErrs []error
			wg.Add(claimers)
			for i := 0; i < claimers; i++ {
				go func() {
					defer wg.Done()
					<-start
					_, ok, err := a.claimWorkspaceTask(ctx, who.workspace)
					mu.Lock()
					defer mu.Unlock()
					if err != nil {
						claimErrs = append(claimErrs, err)
					}
					if ok {
						claimed++
					}
				}()
			}
			close(start)
			wg.Wait()

			if len(claimErrs) != 0 {
				t.Fatalf("claim errors: %v", claimErrs)
			}
			var running int
			if err := a.db.pool.QueryRow(ctx,
				"SELECT count(*) FROM bot_tasks WHERE workspace_id=$1 AND status='running'",
				who.workspace,
			).Scan(&running); err != nil {
				t.Fatal(err)
			}
			if running > 2 {
				t.Fatalf("workspace concurrency exceeded: running=%d", running)
			}
			expectedClaims := 2 - initialRunning
			if expectedClaims < 0 {
				expectedClaims = 0
			}
			if claimed != expectedClaims {
				t.Fatalf("claimed=%d want=%d initial_running=%d", claimed, expectedClaims, initialRunning)
			}
			if running != initialRunning+expectedClaims {
				t.Fatalf("running=%d want=%d", running, initialRunning+expectedClaims)
			}
		})
	}
}

func TestClaimWorkspaceTaskHonorsConfiguredAdmissionLimit(t *testing.T) {
	a := testDB(t)
	a.cfg.workspaceConcurrency = 1
	ctx := context.Background()
	who := testActor(t, a)
	bot, err := a.saveBot(ctx, who, Bot{Name: "Worker", Nickname: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err = a.enqueue(ctx, who, "ciatto", "queued job", "", []Bot{bot}, fmt.Sprintf("configured-limit-key-%d", i), "", 0, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, claimed, err := a.claimWorkspaceTask(ctx, who.workspace); err != nil || !claimed {
		t.Fatalf("first claim: %v %v", claimed, err)
	}
	if _, claimed, err := a.claimWorkspaceTask(ctx, who.workspace); err != nil || claimed {
		t.Fatalf("configured admission exceeded: %v %v", claimed, err)
	}
}
