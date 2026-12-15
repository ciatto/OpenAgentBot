package main

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func TestMultiTargetIdempotencyReplayReturnsOriginalTaskSet(t *testing.T) {
	for _, targetCount := range []int{1, 2, 3, 4} {
		t.Run(string(rune('0'+targetCount))+" targets", func(t *testing.T) {
			a := testDB(t)
			ctx := context.Background()
			who := testActor(t, a)

			targets := make([]Bot, 0, targetCount)
			for i := 0; i < targetCount; i++ {
				bot, err := a.saveBot(ctx, who, Bot{
					Name:     "Worker " + string(rune('A'+i)),
					Nickname: "worker_" + string(rune('a'+i)),
					Role:     "Especialista",
				})
				if err != nil {
					t.Fatal(err)
				}
				targets = append(targets, bot)
			}

			key := "multitarget-idempotency-key-" + string(rune('0'+targetCount))
			input := "Façam uma revisão em conjunto"
			original, err := a.enqueue(ctx, who, "ciatto", input, "", targets, key, "", 0, false)
			if err != nil {
				t.Fatal(err)
			}
			if len(original) != targetCount {
				t.Fatalf("original task ids=%v, want %d", original, targetCount)
			}

			replayed, err := a.enqueue(ctx, who, "ciatto", input, "", targets, key, "", 0, false)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(replayed, original) {
				t.Fatalf("idempotent replay returned %v, want original task set %v", replayed, original)
			}

			var tasks int
			if err := a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_tasks WHERE workspace_id=$1", who.workspace).Scan(&tasks); err != nil {
				t.Fatal(err)
			}
			if tasks != targetCount {
				t.Fatalf("idempotent replay created duplicate tasks: %d, want %d", tasks, targetCount)
			}

			_, err = a.enqueue(ctx, who, "ciatto", input+" alterado", "", targets, key, "", 0, false)
			if !errors.Is(err, errConflict) {
				t.Fatalf("same idempotency key with changed payload error=%v, want conflict", err)
			}
		})
	}
}
