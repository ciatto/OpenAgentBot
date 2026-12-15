package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

func resolveBotTargetV2(target string, bots []Bot, self string) (Bot, error) {
	target = strings.TrimSpace(target)
	if target == "" || target == "self" {
		target = self
	}
	// Stable IDs take precedence over nicknames, especially the reserved self.
	for _, b := range bots {
		if b.ID == target {
			return b, nil
		}
	}
	nickname := strings.TrimPrefix(strings.ToLower(target), "@")
	for _, b := range bots {
		if b.Nickname == nickname {
			return b, nil
		}
	}
	return Bot{}, errInvalid
}

func mergeBotPatchV2(current Bot, patch Bot) Bot {
	if strings.TrimSpace(patch.Name) != "" {
		current.Name = patch.Name
	}
	if strings.TrimSpace(patch.Nickname) != "" {
		current.Nickname = patch.Nickname
	}
	if strings.TrimSpace(patch.Role) != "" {
		current.Role = patch.Role
	}
	if patch.Instructions != "" {
		current.Instructions = patch.Instructions
	}
	if patch.Memory != "" {
		current.Memory = patch.Memory
	}
	if patch.Status != "" {
		current.Status = patch.Status
	}
	if patch.Personality != nil {
		current.Personality = patch.Personality
	}
	if patch.Capabilities != nil {
		current.Capabilities = patch.Capabilities
	}
	if patch.Responsibilities != nil {
		current.Responsibilities = patch.Responsibilities
	}
	return current
}

func (a *application) performActionV2(ctx context.Context, who actor, t task, bot Bot, act action, step int) (any, error) {
	if t.Callback {
		return nil, errors.New("callback return lane does not execute actions")
	}
	requester := who
	who.subject = bot.ID

	switch act.Action {
	case "connect_plugin":
		if act.Connection == nil {
			return nil, errInvalid
		}
		return a.connectCoordinatorPlugin(ctx, t, *act.Connection)
	case "import_skill":
		if act.SkillImport == nil {
			return nil, errInvalid
		}
		return a.importCoordinatorSkill(ctx, t, *act.SkillImport)
	case "inspect_ai_quota":
		return a.inspectCoordinatorAIQuota(ctx, t)
	case "inspect_models":
		return a.inspectCoordinatorModelsCatalog(ctx, t, act.Offset, act.Catalog)
	case "inspect_workspace":
		return a.inspectCoordinatorWorkspace(ctx, t, act)
	case "update_workspace_appearance":
		return a.updateCoordinatorAppearance(ctx, t, act.Arguments)
	case "update_workspace_default_model":
		return a.updateCoordinatorDefaultModel(ctx, t, act.Arguments)
	case "update_workspace_maintenance":
		return a.updateCoordinatorMaintenance(ctx, t, act.Arguments)
	case "inspect_task":
		return a.inspectCoordinatorTask(ctx, t, act.Target, act.Offset)
	case "inspect_archived":
		return a.inspectArchivedResources(ctx, t, act.Offset)
	case "delete_bot", "restore_bot", "delete_group", "restore_group":
		return a.coordinatorResourceLifecycle(ctx, t, act)
	case "set_plugin_permissions":
		return a.setCoordinatorPluginPermissions(ctx, t, act)
	case "refresh_plugin":
		return a.refreshCoordinatorPlugin(ctx, t, act.PluginID)
	case "create_bot":
		act.Bot.ID = ""
		act.Bot.Revision = 0
		act.Bot.Memory = ""
		return a.saveBotWithAdmission(ctx, who, act.Bot, &t)

	case "update_bot":
		bots, e := a.bots(ctx, who.workspace)
		if e != nil {
			return nil, e
		}
		current, e := resolveBotTargetV2(act.Target, bots, bot.ID)
		if e != nil {
			return nil, e
		}
		return a.saveBot(ctx, who, mergeBotPatchV2(current, act.Bot))

	case "create_group":
		act.Group.ID = ""
		return a.saveGroup(ctx, who, act.Group)

	case "update_group":
		groups, e := a.groups(ctx, who.workspace)
		if e != nil {
			return nil, e
		}
		for _, group := range groups {
			if group.ID != strings.TrimSpace(act.Target) {
				continue
			}
			if strings.TrimSpace(act.Group.Name) != "" {
				group.Name = act.Group.Name
			}
			if act.Group.Context != "" {
				group.Context = act.Group.Context
			}
			if act.Group.Members != nil {
				group.Members = act.Group.Members
			}
			if act.Group.Kind != "" {
				group.Kind = act.Group.Kind
			}
			if act.Group.ParentID != nil {
				group.ParentID = act.Group.ParentID
			}
			return a.saveGroup(ctx, who, group)
		}
		return nil, errInvalid

	case "remember":
		bot.Memory = act.Memory
		return a.saveBot(ctx, who, bot)

	case "remember_item":
		if act.MemoryItem.BotID == "self" {
			act.MemoryItem.BotID = bot.ID
		}
		return a.saveMemoryItem(ctx, who, act.MemoryItem, t)

	case "learn_skill":
		if act.Skill.BotID == "" || act.Skill.BotID == "self" {
			act.Skill.BotID = bot.ID
		}
		act.Skill.SourceKind = "learned"
		act.Skill.SourceRef = ""
		act.Skill.SourceVersion = ""
		act.Skill.FormatVersion = "ciatto/v1"
		act.Skill.License = ""
		act.Skill.Compatibility = ""
		act.Skill.AllowedTools = ""
		act.Skill.Metadata = nil
		act.Skill.TrustLevel = "workspace"
		act.Skill.ContentHash = ""
		return a.saveSkill(ctx, who, act.Skill, t)

	case "create_schedule":
		act.Schedule.ID = ""
		act.Schedule.Revision = 0
		if act.Schedule.BotID == "" || act.Schedule.BotID == "self" {
			act.Schedule.BotID = bot.ID
		}
		return a.saveScheduleInternal(ctx, who, act.Schedule, fmt.Sprintf("%s:schedule:%d", t.ID, step))

	case "update_schedule":
		if act.Schedule.ID == "" {
			act.Schedule.ID = act.ScheduleID
		}
		if act.Schedule.BotID == "" || act.Schedule.BotID == "self" {
			act.Schedule.BotID = bot.ID
		}
		return a.saveScheduleInternal(ctx, who, act.Schedule, fmt.Sprintf("%s:schedule:%d", t.ID, step))

	case "schedule_control":
		id := act.ScheduleID
		if id == "" {
			id = act.Target
		}
		return a.scheduleControlInternal(ctx, who, id, act.ScheduleAction)

	case "set_policy":
		return a.saveCoordinatorPolicy(ctx, t, act.Policy)

	case "delegate":
		if strings.TrimSpace(act.Task) == "" || len(act.Task) > 16000 {
			return nil, errInvalid
		}
		bots, e := a.bots(ctx, who.workspace)
		if e != nil {
			return nil, e
		}
		manifests, mErr := a.capabilityManifests(ctx, who.workspace, bots, t.Input+"\n"+act.Task)
		if mErr != nil {
			return nil, mErr
		}
		for _, currentManifest := range manifests {
			if (bot.ID != "ciatto" || requester.role != "owner") && currentManifest.BotID == bot.ID && objectiveNamesGrantedTool(currentManifest, t.Input) {
				return nil, errors.New("current executor already owns the explicitly requested plugin/tool; delegation is not allowed")
			}
		}
		if objectiveRequiresLocalAdministration(act.Task) {
			return nil, errors.New("local administration action must execute directly; delegation is not allowed")
		}
		target := act.Target
		if target == "" {
			target = act.Nickname
		}
		recipient, e := resolveBotTargetV2(target, bots, "")
		if e != nil || recipient.ID == bot.ID {
			return nil, errInvalid
		}
		var recipientManifest capabilityManifest
		for _, candidate := range manifests {
			if candidate.BotID == recipient.ID {
				recipientManifest = candidate
				break
			}
		}
		if !validateDelegationCapability(recipientManifest, t.Input+"\n"+act.Task) {
			return nil, errors.New("recipient lacks required plugin/tool capability")
		}
		if strings.HasPrefix(t.Channel, "group_") {
			members, _, err := a.channel(ctx, who.workspace, t.Channel)
			if err != nil {
				return nil, err
			}
			found := false
			for _, member := range members {
				if member.ID == recipient.ID {
					found = true
					break
				}
			}
			if !found {
				return nil, errInvalid
			}
		}
		inheritedBudget, budgetErr := a.executionBudgetForTask(ctx, t)
		if budgetErr != nil {
			return nil, budgetErr
		}
		opts := enqueueOptions{Delegation: &t, Budget: &inheritedBudget}
		if bot.ID == "ciatto" && requester.role == "owner" {
			owner, authErr := a.coordinatorOwner(ctx, t)
			if authErr != nil {
				return nil, authErr
			}
			who = owner
			opts.ReviewParent = &t
		}
		ids, e := a.enqueueWithOptions(ctx, who, t.Channel, act.Task, bot.ID, []Bot{recipient}, fmt.Sprintf("%s:delegate:%d", t.ID, step), t.RootID, t.Depth+1, opts)
		return map[string]any{
			"status": "queued", "task_ids": ids, "recipient_id": recipient.ID,
			"recipient": recipient.Nickname, "role": recipient.Role,
		}, e

	case "plugin":
		var authority *task
		if bot.ID == "ciatto" && requester.role == "owner" {
			authority = &t
		}
		raw, e := a.callPluginWithAuthority(ctx, who.workspace, bot.ID, act.PluginID, act.Tool, act.Arguments, authority, act.ResultQuery)
		if e != nil {
			return nil, e
		}
		return a.normalizeExecutedPluginEvidence(ctx, who.workspace, act, raw)

	default:
		return nil, errInvalid
	}
}
