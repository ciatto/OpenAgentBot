package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/ciatto/OpenAgentBot/internal/mcpbridge"
)

func TestBridgeToolGroupsPreserveCatalogAndQuietControl(t *testing.T) {
	a := &application{}
	who := actor{workspace: "fixture"}
	bot := Bot{ID: "fixture_bot"}
	var mu sync.Mutex
	var quiet bool
	check := func(specs []mcpbridge.ToolSpec, expected string, direct bool) {
		t.Helper()
		names := make([]string, 0, len(specs))
		seen := map[string]bool{}
		for _, spec := range specs {
			name := spec.Namespace + "." + spec.Name
			if seen[name] || spec.Handler == nil || spec.Direct != direct {
				t.Fatalf("invalid catalog member %s", name)
			}
			if len(spec.InputSchema) != 0 && !json.Valid(spec.InputSchema) {
				t.Fatalf("invalid schema %s", name)
			}
			seen[name] = true
			names = append(names, name)
		}
		if strings.Join(names, ",") != expected {
			t.Fatalf("unexpected catalog: %v", names)
		}
	}
	base := "ciatto.list_agents,ciatto.send_message,ciatto.delegate_parallel,ciatto.review_delegation,ciatto.remember,ciatto.search_memories,ciatto.forget_memory,ciatto.attach_files_to_response,ciatto.react_to_user_message,ciatto.routine_no_update,ciatto.routine_report_failure,ciatto.ask_user,ciatto.generate_image"
	direct := a.bridgeDirectTools(who, task{}, bot, t.TempDir(), false, &mu, &quiet)
	check(direct, base, true)
	check(a.bridgeDirectTools(who, task{}, bot, t.TempDir(), true, &mu, &quiet), base+",ciatto.channel_reply,ciatto.channel_result", true)
	for _, spec := range direct {
		if spec.Name == "routine_no_update" {
			res, err := spec.Handler(context.Background(), json.RawMessage("{}"))
			if err != nil || res.IsError || !quiet {
				t.Fatalf("quiet control failed: %v %v", res.IsError, err)
			}
		}
	}
	check(a.bridgeWorkspaceTools(who, bot), "workflow.list,workflow.run,knowledge.search,media.generate_video,media.analyze,tables.read,tables.upsert_row,extension.list_tabs,extension.run_action,extension.x_read,crm.list_contacts,crm.upsert_contact,crm.log_interaction,channels.send_external", false)
	check(a.bridgeBrowserTools(who, bot, t.TempDir()), "", false)
	check(a.bridgeComputerTools(task{}, bot), "", false)
}
