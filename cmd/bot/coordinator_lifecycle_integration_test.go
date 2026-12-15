package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

func TestCoordinatorArchivesAndRestoresBotWithoutRevivingAccess(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	ctx := context.Background()
	plugin := coordinatorPlugin(t, f)
	if _, err := f.a.setCoordinatorPluginPermissions(ctx, tk, action{PluginID: plugin, Target: f.bot.ID, PermissionOperation: "grant", Tools: []string{"read"}}); err != nil {
		t.Fatal(err)
	}
	group, err := f.a.saveGroup(ctx, f.owner, Group{Name: "Fixture team", Members: []string{coordinator.ID, f.bot.ID}})
	if err != nil {
		t.Fatal(err)
	}
	empty, err := f.a.saveGroup(ctx, f.owner, Group{Name: "Worker-only fixture", Members: []string{f.bot.ID}})
	if err != nil {
		t.Fatal(err)
	}
	schedule, err := f.a.saveScheduleInternal(ctx, f.owner, Schedule{BotID: f.bot.ID, Title: "Fixture routine", Objective: "Fixture only", Kind: "interval", Timezone: "UTC", IntervalMinutes: 60, Days: []int{0, 1, 2, 3, 4, 5, 6}}, "lifecycle-fixture")
	if err != nil {
		t.Fatal(err)
	}
	child := reviewWorker(t, f, tk, coordinator, 0)
	if _, err = f.a.db.pool.Exec(ctx, `INSERT INTO bot_messages(workspace_id,id,channel_id,sender_id,sender_name,role,content,status,task_id) VALUES($1,'history-fixture',$2,$2,'Engineer','bot','Preserved historical delivery','complete',$3)`, f.ws, f.bot.ID, child.ID); err != nil {
		t.Fatal(err)
	}
	result, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "delete_bot", Target: f.bot.ID, ExpectedRevision: f.bot.Revision}, 1)
	if err != nil || result.(map[string]any)["status"] != "archived" {
		t.Fatalf("archive: %#v %v", result, err)
	}
	live, _ := f.a.bots(ctx, f.ws)
	if len(live) != 1 || live[0].ID != "ciatto" {
		t.Fatalf("archived bot still operational: %+v", live)
	}
	archived, _ := f.a.botsByArchived(ctx, f.ws, true)
	if len(archived) != 1 || archived[0].Memory != f.bot.Memory || archived[0].Status != "paused" {
		t.Fatalf("private history lost: %+v", archived)
	}
	groups, _ := f.a.groups(ctx, f.ws)
	if len(groups) != 1 || groups[0].ID != group.ID || len(groups[0].Members) != 1 || groups[0].Members[0] != "ciatto" {
		t.Fatalf("membership not detached: %+v", groups)
	}
	archivedGroups, _ := f.a.groupsByArchived(ctx, f.ws, true)
	if len(archivedGroups) != 1 || archivedGroups[0].ID != empty.ID {
		t.Fatalf("empty team not archived: %+v", archivedGroups)
	}
	var childStatus, scheduleStatus string
	var granted bool
	var messages int
	_ = f.a.db.pool.QueryRow(ctx, "SELECT status FROM bot_tasks WHERE workspace_id=$1 AND id=$2", f.ws, child.ID).Scan(&childStatus)
	_ = f.a.db.pool.QueryRow(ctx, "SELECT status FROM bot_schedules WHERE workspace_id=$1 AND id=$2", f.ws, schedule.ID).Scan(&scheduleStatus)
	_ = f.a.db.pool.QueryRow(ctx, "SELECT grants ? $3 FROM bot_plugins WHERE workspace_id=$1 AND id=$2", f.ws, plugin, f.bot.ID).Scan(&granted)
	_ = f.a.db.pool.QueryRow(ctx, "SELECT count(*) FROM bot_messages WHERE workspace_id=$1 AND id='history-fixture'", f.ws).Scan(&messages)
	if childStatus != "cancelled" || scheduleStatus != "archived" || granted || messages != 1 {
		t.Fatalf("retirement effects: task=%s schedule=%s grant=%t history=%d", childStatus, scheduleStatus, granted, messages)
	}
	if _, err = f.a.saveBot(ctx, f.owner, f.bot); err == nil {
		t.Fatal("ordinary save revived archived bot")
	}
	if _, err = f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "restore_group", Target: empty.ID, ExpectedRevision: archivedGroups[0].Revision}, 2); err == nil {
		t.Fatal("restored group with archived member")
	}
	inspection, err := f.a.inspectArchivedResources(ctx, tk, 0)
	raw, _ := json.Marshal(inspection)
	if err != nil || strings.Contains(string(raw), f.bot.Memory) {
		t.Fatalf("archive inspection leaked private data: %s %v", raw, err)
	}
	if _, err = f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "restore_bot", Target: f.bot.ID, ExpectedRevision: archived[0].Revision}, 3); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "restore_group", Target: empty.ID, ExpectedRevision: archivedGroups[0].Revision}, 4); err != nil {
		t.Fatal(err)
	}
	live, _ = f.a.bots(ctx, f.ws)
	for _, b := range live {
		if b.ID == f.bot.ID && (b.Status != "paused" || b.Memory != f.bot.Memory) {
			t.Fatal("restore changed identity/memory or resumed execution")
		}
	}
	_ = f.a.db.pool.QueryRow(ctx, "SELECT grants ? $3 FROM bot_plugins WHERE workspace_id=$1 AND id=$2", f.ws, plugin, f.bot.ID).Scan(&granted)
	_ = f.a.db.pool.QueryRow(ctx, "SELECT status FROM bot_schedules WHERE workspace_id=$1 AND id=$2", f.ws, schedule.ID).Scan(&scheduleStatus)
	if granted || scheduleStatus != "archived" {
		t.Fatal("restore silently reactivated access/routine")
	}
}

func TestLifecycleContainmentKeepsArchivedResourcesHidden(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	ctx := context.Background()
	if _, err := f.a.coordinatorResourceLifecycle(ctx, tk, action{Action: "delete_bot", Target: f.bot.ID, ExpectedRevision: f.bot.Revision}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CIATTO_BOT_RESOURCE_LIFECYCLE_ENABLED", "false")
	if _, err := f.a.coordinatorResourceLifecycle(ctx, tk, action{Action: "restore_bot", Target: f.bot.ID, ExpectedRevision: f.bot.Revision + 1}); err == nil {
		t.Fatal("containment did not stop lifecycle mutation")
	}
	live, err := f.a.bots(ctx, f.ws)
	if err != nil || len(live) != 1 || live[0].ID != "ciatto" {
		t.Fatal("containment revived hidden resource")
	}
	if _, err = f.a.inspectArchivedResources(ctx, tk, 0); err != nil {
		t.Fatalf("containment lost diagnostic access: %v", err)
	}
}

func TestCoordinatorCannotDeleteSelfOrCrossWorkspaceAndRequiresRevision(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	other, _, _ := coordinatorFixture(t)
	ctx := context.Background()
	for _, target := range []string{"self", "ciatto", "@ciatto", other.bot.ID} {
		if _, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "delete_bot", Target: target, ExpectedRevision: 1}, 0); err == nil {
			t.Fatalf("deleted protected/foreign target %s", target)
		}
	}
	for _, revision := range []int64{0, f.bot.Revision + 1} {
		if _, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "delete_bot", Target: f.bot.ID, ExpectedRevision: revision}, 0); err == nil {
			t.Fatal("accepted missing/stale revision")
		}
	}
	for _, alter := range []task{{ID: tk.ID, Workspace: f.ws, BotID: f.bot.ID}, {ID: tk.ID, Workspace: f.ws, BotID: "ciatto", Callback: true}} {
		if _, err := f.a.coordinatorResourceLifecycle(ctx, alter, action{Action: "delete_bot", Target: f.bot.ID, ExpectedRevision: 1}); !errors.Is(err, errActionDenied) {
			t.Fatalf("specialist/callback archived bot: %v", err)
		}
	}
}

func TestGroupDeletionPreservesBotsAndRequiresHierarchyReorganization(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	ctx := context.Background()
	sector, err := f.a.saveGroup(ctx, f.owner, Group{Name: "Fixture sector", Kind: "sector", Members: []string{f.bot.ID}})
	if err != nil {
		t.Fatal(err)
	}
	team, err := f.a.saveGroup(ctx, f.owner, Group{Name: "Fixture team", Kind: "team", ParentID: &sector.ID, Members: []string{coordinator.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.coordinatorResourceLifecycle(ctx, tk, action{Action: "delete_group", Target: sector.ID, ExpectedRevision: sector.Revision}); err == nil {
		t.Fatal("orphaned active child team")
	}
	if _, err = f.a.coordinatorResourceLifecycle(ctx, tk, action{Action: "delete_bot", Target: f.bot.ID, ExpectedRevision: f.bot.Revision}); err == nil {
		t.Fatal("orphaned sector by deleting last member")
	}
	var status string
	_ = f.a.db.pool.QueryRow(ctx, "SELECT status FROM bots WHERE workspace_id=$1 AND id=$2", f.ws, f.bot.ID).Scan(&status)
	if status != "active" {
		t.Fatal("failed hierarchy operation was not atomic")
	}
	if _, err = f.a.coordinatorResourceLifecycle(ctx, tk, action{Action: "delete_group", Target: team.ID, ExpectedRevision: team.Revision}); err != nil {
		t.Fatal(err)
	}
	if _, err = f.a.coordinatorResourceLifecycle(ctx, tk, action{Action: "delete_group", Target: sector.ID, ExpectedRevision: sector.Revision}); err != nil {
		t.Fatal(err)
	}
	bots, _ := f.a.bots(ctx, f.ws)
	groups, _ := f.a.groups(ctx, f.ws)
	if len(bots) != 2 || len(groups) != 0 {
		t.Fatalf("group deletion affected bots: %d bots %d groups", len(bots), len(groups))
	}
	if _, err = f.a.saveGroup(ctx, f.owner, team); err == nil {
		t.Fatal("ordinary save revived archived group")
	}
}

func TestArchiveConcurrentRequestsDoNotDuplicateRevisions(t *testing.T) {
	f, _, tk := coordinatorFixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.a.coordinatorResourceLifecycle(context.Background(), tk, action{Action: "delete_bot", Target: f.bot.ID, ExpectedRevision: f.bot.Revision})
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	success := 0
	for err := range errs {
		if err == nil {
			success++
		}
	}
	if success != 1 {
		t.Fatalf("archive successes=%d", success)
	}
	var audits int
	_ = f.a.db.pool.QueryRow(context.Background(), "SELECT count(*) FROM bot_audit WHERE workspace_id=$1 AND resource_id=$2 AND action='bot.archived'", f.ws, f.bot.ID).Scan(&audits)
	if audits != 1 {
		t.Fatalf("duplicate archive audit/revision: %d", audits)
	}
}

func TestRealChainIDCreationBudgetSurvivesArchive(t *testing.T) {
	f, coordinator, tk := coordinatorFixture(t)
	ctx := context.Background()
	var created Bot
	for i, nick := range []string{"fixture_one", "fixture_two"} {
		result, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "create_bot", Bot: Bot{Name: nick, Nickname: nick}}, i)
		if err != nil {
			t.Fatal(err)
		}
		created = result.(Bot)
	}
	if _, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "delete_bot", Target: created.ID, ExpectedRevision: created.Revision}, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := f.a.performActionV2(ctx, f.owner, tk, coordinator, action{Action: "create_bot", Bot: Bot{Name: "Third", Nickname: "fixture_three"}}, 3); !errors.Is(err, errTeamGrowthBudget) {
		t.Fatalf("random chain ID/archive reset creation budget: %v", err)
	}
}
