package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Schema v1 intentionally covers only agents and groups; it must not silently
// ignore policies, grants or skills supplied by a manifest from another app.
type teamManifest struct {
	Version int         `yaml:"version" json:"version"`
	Agents  []teamAgent `yaml:"agents" json:"agents"`
	Groups  []teamGroup `yaml:"groups,omitempty" json:"groups,omitempty"`
}

type teamAgent struct {
	Nickname     string `yaml:"nickname" json:"nickname"`
	Name         string `yaml:"name" json:"name"`
	Role         string `yaml:"role" json:"role"`
	Instructions string `yaml:"instructions,omitempty" json:"instructions,omitempty"`
	ModelID      string `yaml:"model_id,omitempty" json:"model_id,omitempty"`
	AutonomyMode string `yaml:"autonomy_mode,omitempty" json:"autonomy_mode,omitempty"`
}

type teamGroup struct {
	Name    string   `yaml:"name" json:"name"`
	Kind    string   `yaml:"kind,omitempty" json:"kind,omitempty"`
	Parent  string   `yaml:"parent,omitempty" json:"parent,omitempty"`
	Context string   `yaml:"context,omitempty" json:"context,omitempty"`
	Members []string `yaml:"members" json:"members"`
}

type teamChange struct {
	Resource         string   `json:"resource"`
	Key              string   `json:"key"`
	Action           string   `json:"action"`
	Fields           []string `json:"fields,omitempty"`
	ID               string   `json:"id,omitempty"`
	ExpectedRevision int64    `json:"expected_revision,omitempty"`
}

type teamPlan struct {
	ManifestSHA256    string       `json:"manifest_sha256"`
	SchemaVersion     int          `json:"schema_version"`
	DryRun            bool         `json:"dry_run"`
	SnapshotNonAtomic bool         `json:"snapshot_non_atomic"`
	NoImplicitDeletes bool         `json:"no_implicit_deletes"`
	Agents            int          `json:"agents"`
	Groups            int          `json:"groups"`
	Changes           []teamChange `json:"changes"`
}

type remoteAgent struct {
	ID           string `json:"id"`
	Nickname     string `json:"nickname"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	Instructions string `json:"instructions"`
	ModelID      string `json:"model_id"`
	AutonomyMode string `json:"autonomy_mode"`
	Revision     int64  `json:"revision"`
	Status       string `json:"status"`
}

type remoteGroup struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	ParentID *string  `json:"parent_id,omitempty"`
	Context  string   `json:"context"`
	Members  []string `json:"members"`
	Revision int64    `json:"revision"`
}

var manifestNickname = regexp.MustCompile("^[a-z][a-z0-9_]{1,31}$")
var manifestModel = regexp.MustCompile("^[a-zA-Z0-9][a-zA-Z0-9._/-]{0,125}$")

func rejectYAMLAliases(node *yaml.Node) error {
	if node == nil {
		return nil
	}
	if node.Kind == yaml.AliasNode || (node.Tag != "" && strings.HasPrefix(node.Tag, "!") && !strings.HasPrefix(node.Tag, "!!")) {
		return errors.New("YAML aliases and custom tags are not supported")
	}
	for i := range node.Content {
		if err := rejectYAMLAliases(node.Content[i]); err != nil {
			return err
		}
	}
	return nil
}

func parseTeamManifest(raw []byte) (teamManifest, string, error) {
	var manifest teamManifest
	if len(raw) == 0 || len(raw) > 256<<10 {
		return manifest, "", errors.New("team manifest must be between 1 and 256 KiB")
	}
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return manifest, "", errors.New("invalid YAML manifest")
	}
	if err := rejectYAMLAliases(&root); err != nil {
		return manifest, "", err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&manifest); err != nil {
		return manifest, "", fmt.Errorf("invalid team manifest: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return manifest, "", errors.New("only one YAML document is allowed")
	}
	if manifest.Version != 1 && manifest.Version != 2 {
		return manifest, "", errors.New("team manifest version must equal 1 or 2")
	}
	if len(manifest.Agents) < 1 || len(manifest.Agents) > 100 || len(manifest.Groups) > 50 {
		return manifest, "", errors.New("team must define 1-100 agents and at most 50 groups")
	}
	seen := map[string]bool{}
	for i := range manifest.Agents {
		a := &manifest.Agents[i]
		a.Nickname = strings.TrimSpace(a.Nickname)
		a.Name = strings.TrimSpace(a.Name)
		a.Role = strings.TrimSpace(a.Role)
		a.ModelID = strings.TrimSpace(a.ModelID)
		a.AutonomyMode = strings.TrimSpace(a.AutonomyMode)
		if !manifestNickname.MatchString(a.Nickname) || seen[a.Nickname] || a.Name == "" || len(a.Name) > 80 || a.Role == "" || len(a.Role) > 150 || len(a.Instructions) > 16000 {
			return teamManifest{}, "", fmt.Errorf("invalid or duplicate agent at index %d", i)
		}
		if a.ModelID != "" && !manifestModel.MatchString(a.ModelID) {
			return teamManifest{}, "", fmt.Errorf("invalid model for agent %s", a.Nickname)
		}
		switch a.AutonomyMode {
		case "", "supervised", "autonomous", "enterprise":
		default:
			return teamManifest{}, "", fmt.Errorf("invalid autonomy_mode for agent %s", a.Nickname)
		}
		seen[a.Nickname] = true
	}
	groupNames := map[string]string{}
	groupKinds := map[string]string{}
	for i := range manifest.Groups {
		g := &manifest.Groups[i]
		g.Name = strings.TrimSpace(g.Name)
		g.Kind = strings.TrimSpace(g.Kind)
		g.Parent = strings.TrimSpace(g.Parent)
		if g.Kind == "" {
			g.Kind = "team"
		}
		if g.Kind != "team" && g.Kind != "sector" {
			return teamManifest{}, "", fmt.Errorf("invalid group kind for %s", g.Name)
		}
		key := strings.ToLower(g.Name)
		if key == "" || len(g.Name) > 80 || groupNames[key] != "" || len(g.Context) > 16000 || len(g.Members) < 1 || len(g.Members) > 16 {
			return teamManifest{}, "", fmt.Errorf("invalid or duplicate group at index %d", i)
		}
		if manifest.Version == 1 && (g.Kind != "team" || g.Parent != "") {
			return teamManifest{}, "", errors.New("sector/parent hierarchy requires team manifest version 2")
		}
		if g.Kind == "sector" && g.Parent != "" {
			return teamManifest{}, "", fmt.Errorf("sector %s cannot have a parent", g.Name)
		}
		groupNames[key], groupKinds[key] = g.Name, g.Kind
		membership := map[string]bool{}
		for j, nick := range g.Members {
			nick = strings.TrimSpace(nick)
			if !seen[nick] || membership[nick] {
				return teamManifest{}, "", fmt.Errorf("group %s references missing or repeated manifest agent %s", g.Name, nick)
			}
			membership[nick] = true
			g.Members[j] = nick
		}
		sort.Strings(g.Members)
	}
	for _, g := range manifest.Groups {
		if g.Parent == "" {
			continue
		}
		parentKey := strings.ToLower(g.Parent)
		if strings.EqualFold(g.Parent, g.Name) || groupNames[parentKey] == "" || groupKinds[parentKey] != "sector" || g.Kind != "team" {
			return teamManifest{}, "", fmt.Errorf("group %s must reference a sector parent", g.Name)
		}
	}
	sort.Slice(manifest.Agents, func(i, j int) bool { return manifest.Agents[i].Nickname < manifest.Agents[j].Nickname })
	sort.Slice(manifest.Groups, func(i, j int) bool {
		return strings.ToLower(manifest.Groups[i].Name) < strings.ToLower(manifest.Groups[j].Name)
	})
	canonical, _ := json.Marshal(manifest)
	digest := sha256.Sum256(canonical)
	return manifest, hex.EncodeToString(digest[:]), nil
}

func buildTeamPlan(m teamManifest, manifestHash string, remoteAgents []remoteAgent, remoteGroups []remoteGroup) (teamPlan, error) {
	p := teamPlan{ManifestSHA256: manifestHash, SchemaVersion: m.Version, DryRun: true, SnapshotNonAtomic: true, NoImplicitDeletes: true, Agents: len(m.Agents), Groups: len(m.Groups), Changes: []teamChange{}}
	existing := map[string]remoteAgent{}
	idToNick := map[string]string{}
	for _, a := range remoteAgents {
		if a.ID == "" || a.Nickname == "" || existing[a.Nickname].ID != "" {
			return teamPlan{}, errors.New("remote agent identity is ambiguous")
		}
		existing[a.Nickname] = a
		idToNick[a.ID] = a.Nickname
	}
	for _, a := range m.Agents {
		old, ok := existing[a.Nickname]
		if !ok {
			p.Changes = append(p.Changes, teamChange{Resource: "agent", Key: a.Nickname, Action: "create"})
			continue
		}
		fields := []string{}
		if old.Name != a.Name {
			fields = append(fields, "name")
		}
		if old.Role != a.Role {
			fields = append(fields, "role")
		}
		if old.Instructions != a.Instructions {
			fields = append(fields, "instructions")
		}
		// Omitted optional fields mean KEEP EXISTING. Never implicitly increase
		// autonomy or overwrite model selection with an empty YAML value.
		if a.ModelID != "" && old.ModelID != a.ModelID {
			fields = append(fields, "model_id")
		}
		if a.AutonomyMode != "" && old.AutonomyMode != a.AutonomyMode {
			fields = append(fields, "autonomy_mode")
		}
		if len(fields) > 0 {
			p.Changes = append(p.Changes, teamChange{Resource: "agent", Key: a.Nickname, Action: "update", ID: old.ID, ExpectedRevision: old.Revision, Fields: fields})
		}
	}
	groupsByName := map[string]remoteGroup{}
	groupNameByID := map[string]string{}
	for _, g := range remoteGroups {
		key := strings.ToLower(strings.TrimSpace(g.Name))
		if key == "" || g.ID == "" || groupsByName[key].ID != "" {
			return teamPlan{}, errors.New("remote group identity is ambiguous")
		}
		groupsByName[key] = g
		groupNameByID[g.ID] = g.Name
	}
	for _, g := range m.Groups {
		old, ok := groupsByName[strings.ToLower(g.Name)]
		// A v1 plan cannot detach a team assigned to a sector by v2.
		if m.Version == 1 && ok && old.ParentID != nil && strings.TrimSpace(*old.ParentID) != "" {
			return teamPlan{}, errors.New("v1 manifest cannot modify a nested team")
		}
		if !ok {
			p.Changes = append(p.Changes, teamChange{Resource: "group", Key: g.Name, Action: "create"})
			continue
		}
		fields := []string{}
		kind := old.Kind
		if kind == "" {
			kind = "team"
		}
		if kind != g.Kind {
			fields = append(fields, "kind")
		}
		if old.Context != g.Context {
			fields = append(fields, "context")
		}
		oldParent := ""
		if old.ParentID != nil && strings.TrimSpace(*old.ParentID) != "" {
			resolved, ok := groupNameByID[*old.ParentID]
			if !ok {
				return teamPlan{}, errors.New("remote group contains unresolved parent identity")
			}
			oldParent = resolved
		}
		if !strings.EqualFold(oldParent, g.Parent) {
			fields = append(fields, "parent")
		}
		members := make([]string, 0, len(old.Members))
		for _, id := range old.Members {
			nickname, ok := idToNick[id]
			if !ok {
				return teamPlan{}, errors.New("remote group contains unresolved member identity")
			}
			members = append(members, nickname)
		}
		sort.Strings(members)
		if strings.Join(members, "\x00") != strings.Join(g.Members, "\x00") {
			fields = append(fields, "members")
		}
		if len(fields) > 0 {
			p.Changes = append(p.Changes, teamChange{Resource: "group", Key: g.Name, Action: "update", ID: old.ID, ExpectedRevision: old.Revision, Fields: fields})
		}
	}
	sort.Slice(p.Changes, func(i, j int) bool {
		if p.Changes[i].Resource != p.Changes[j].Resource {
			return p.Changes[i].Resource < p.Changes[j].Resource
		}
		return p.Changes[i].Key < p.Changes[j].Key
	})
	return p, nil
}

func teamCommand(ctx context.Context, args []string) (output, int) {
	if len(args) == 0 {
		return output{Command: "team", Error: "usage: team validate|plan|check --file team.yaml"}, exitArgs
	}
	command := "team." + args[0]
	if args[0] != "validate" && args[0] != "plan" && args[0] != "check" && args[0] != "apply" {
		return output{Command: command, Error: "usage: team validate|plan|check|apply --file team.yaml [--check]"}, exitArgs
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	file := flags.String("file", "", "")
	applyCheck := flags.Bool("check", false, "")
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || strings.TrimSpace(*file) == "" || (args[0] != "apply" && *applyCheck) {
		return output{Command: command, Error: "--file team.yaml is required"}, exitArgs
	}
	b, err := os.ReadFile(*file)
	if err != nil {
		return output{Command: command, Error: "team manifest cannot be read"}, exitArgs
	}
	manifest, hash, err := parseTeamManifest(b)
	if err != nil {
		return output{Command: command, Error: err.Error()}, exitArgs
	}
	if args[0] == "validate" {
		out, _ := json.Marshal(map[string]any{"manifest_sha256": hash, "schema_version": manifest.Version, "agents": len(manifest.Agents), "groups": len(manifest.Groups), "applied": false})
		return output{OK: true, Command: command, Status: "valid", Result: out}, exitOK
	}
	client, err := makeClient()
	if err != nil {
		return output{Command: command, Error: err.Error()}, exitArgs
	}
	if args[0] == "apply" {
		reply, status := client.request(ctx, "POST", "/v1/teams/apply", map[string]any{
			"manifest_sha256": hash,
			"manifest":        manifest,
			"dry_run":         *applyCheck,
		})
		reply.Command = command
		if status != exitOK {
			return reply, status
		}
		if *applyCheck && reply.Status == "drift" {
			reply.OK = false
			reply.Error = "manifest differs from remote; no changes were applied"
			return reply, exitIncomplete
		}
		return reply, exitOK
	}
	agentsReply, status := client.request(ctx, "GET", "/v1/agents", nil)
	if status != exitOK {
		agentsReply.Command = command
		return agentsReply, status
	}
	groupsReply, status := client.request(ctx, "GET", "/v1/groups", nil)
	if status != exitOK {
		groupsReply.Command = command
		return groupsReply, status
	}
	var agents struct {
		Agents []remoteAgent `json:"agents"`
	}
	var groups struct {
		Groups []remoteGroup `json:"groups"`
	}
	if json.Unmarshal(agentsReply.Result, &agents) != nil || json.Unmarshal(groupsReply.Result, &groups) != nil {
		return output{Command: command, Error: "invalid remote team snapshot"}, exitRemote
	}
	plan, err := buildTeamPlan(manifest, hash, agents.Agents, groups.Groups)
	if err != nil {
		return output{Command: command, Error: err.Error()}, exitRemote
	}
	out, _ := json.Marshal(plan)
	state := "in_sync"
	if len(plan.Changes) > 0 {
		state = "drift"
	}
	response := output{OK: true, Command: command, Status: state, Result: out}
	if args[0] == "check" && len(plan.Changes) > 0 {
		response.OK = false
		response.Error = "manifest differs from remote; no changes were applied"
		return response, exitIncomplete
	}
	return response, exitOK
}
