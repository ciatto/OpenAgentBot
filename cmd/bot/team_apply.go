package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ciatto/OpenAgentBot/internal/providers"
	"github.com/jackc/pgx/v5"
)

type v1TeamAgent struct {
	Nickname     string `json:"nickname"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	Instructions string `json:"instructions,omitempty"`
	ModelID      string `json:"model_id,omitempty"`
	AutonomyMode string `json:"autonomy_mode,omitempty"`
}
type v1TeamGroup struct {
	Name    string   `json:"name"`
	Kind    string   `json:"kind,omitempty"`
	Parent  string   `json:"parent,omitempty"`
	Context string   `json:"context,omitempty"`
	Members []string `json:"members"`
}
type v1TeamManifest struct {
	Version int           `json:"version"`
	Agents  []v1TeamAgent `json:"agents"`
	Groups  []v1TeamGroup `json:"groups,omitempty"`
}
type v1TeamChange struct {
	Resource         string   `json:"resource"`
	Key              string   `json:"key"`
	Action           string   `json:"action"`
	Fields           []string `json:"fields,omitempty"`
	ID               string   `json:"id,omitempty"`
	ExpectedRevision int64    `json:"expected_revision,omitempty"`
}
type v1TeamApplyRequest struct {
	ManifestSHA256 string         `json:"manifest_sha256"`
	Manifest       v1TeamManifest `json:"manifest"`
	DryRun         bool           `json:"dry_run,omitempty"`
}
type v1TeamApplyReceipt struct {
	ID             string         `json:"id"`
	ManifestSHA256 string         `json:"manifest_sha256"`
	IdempotencyKey string         `json:"idempotency_key"`
	ReceiptSHA256  string         `json:"receipt_sha256"`
	Applied        bool           `json:"applied"`
	DryRun         bool           `json:"dry_run"`
	Changes        []v1TeamChange `json:"changes"`
	CreatedAt      time.Time      `json:"created_at"`
}

func validTeamModelID(v string) bool {
	if v == "" || len(v) > 126 {
		return false
	}
	for i, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || (i > 0 && (r == '.' || r == '_' || r == '/' || r == '-')) {
			continue
		}
		return false
	}
	return true
}
func canonicalTeamManifestHash(m v1TeamManifest) string {
	raw, _ := json.Marshal(m)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
func validateV1TeamManifest(m *v1TeamManifest) error {
	if m == nil || (m.Version != 1 && m.Version != 2) || len(m.Agents) < 1 || len(m.Agents) > 100 || len(m.Groups) > 50 {
		return errInvalid
	}
	seen := map[string]bool{}
	for i := range m.Agents {
		x := &m.Agents[i]
		x.Nickname = strings.TrimSpace(x.Nickname)
		x.Name = strings.TrimSpace(x.Name)
		x.Role = strings.TrimSpace(x.Role)
		x.ModelID = strings.TrimSpace(x.ModelID)
		x.AutonomyMode = strings.TrimSpace(x.AutonomyMode)
		if !nicknamePattern.MatchString(x.Nickname) || seen[x.Nickname] || x.Name == "" || len(x.Name) > 80 || x.Role == "" || len(x.Role) > 160 || len(x.Instructions) > 16000 {
			return errInvalid
		}
		if x.ModelID != "" && !validTeamModelID(x.ModelID) {
			return errInvalid
		}
		switch x.AutonomyMode {
		case "", providers.AutonomySupervised, providers.AutonomyAutonomous, providers.AutonomyEnterprise:
		default:
			return errInvalid
		}
		seen[x.Nickname] = true
	}
	groups := map[string]string{}
	kinds := map[string]string{}
	for i := range m.Groups {
		g := &m.Groups[i]
		g.Name, g.Kind, g.Parent = strings.TrimSpace(g.Name), strings.TrimSpace(g.Kind), strings.TrimSpace(g.Parent)
		if g.Kind == "" {
			g.Kind = "team"
		}
		key := strings.ToLower(g.Name)
		if key == "" || len(g.Name) > 80 || groups[key] != "" || (g.Kind != "team" && g.Kind != "sector") || len(g.Context) > 16000 || len(g.Members) < 1 || len(g.Members) > 16 {
			return errInvalid
		}
		if m.Version == 1 && (g.Kind != "team" || g.Parent != "") {
			return errInvalid
		}
		if g.Kind == "sector" && g.Parent != "" {
			return errInvalid
		}
		members := map[string]bool{}
		for j, nick := range g.Members {
			nick = strings.TrimSpace(nick)
			if !seen[nick] || members[nick] {
				return errInvalid
			}
			members[nick], g.Members[j] = true, nick
		}
		sort.Strings(g.Members)
		groups[key], kinds[key] = g.Name, g.Kind
	}
	for _, g := range m.Groups {
		if g.Parent == "" {
			continue
		}
		key := strings.ToLower(g.Parent)
		if g.Kind != "team" || strings.EqualFold(g.Name, g.Parent) || groups[key] == "" || kinds[key] != "sector" {
			return errInvalid
		}
	}
	sort.Slice(m.Agents, func(i, j int) bool { return m.Agents[i].Nickname < m.Agents[j].Nickname })
	sort.Slice(m.Groups, func(i, j int) bool { return strings.ToLower(m.Groups[i].Name) < strings.ToLower(m.Groups[j].Name) })
	return nil
}
func teamSnapshotTx(ctx context.Context, tx pgx.Tx, ws string) (map[string]Bot, map[string]Group, error) {
	bots := map[string]Bot{}
	rows, err := tx.Query(ctx, `SELECT b.id,b.nickname,b.revision,r.snapshot FROM bots b JOIN bot_revisions r ON r.workspace_id=b.workspace_id AND r.resource_id=b.id AND r.revision=b.revision AND r.kind='bot' WHERE b.workspace_id=$1 AND COALESCE(r.snapshot->>'archived','false')='false'`, ws)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id, nick string
		var rev int64
		var raw []byte
		if err = rows.Scan(&id, &nick, &rev, &raw); err != nil {
			rows.Close()
			return nil, nil, err
		}
		var b Bot
		if json.Unmarshal(raw, &b) != nil || id == "" || nick == "" || bots[nick].ID != "" {
			rows.Close()
			return nil, nil, errConflict
		}
		b.ID = id
		b.Nickname = nick
		b.Revision = rev
		bots[nick] = b
	}
	rows.Close()
	groups := map[string]Group{}
	rows, err = tx.Query(ctx, `SELECT g.id,g.name,g.revision,r.snapshot FROM bot_groups g JOIN bot_revisions r ON r.workspace_id=g.workspace_id AND r.resource_id=g.id AND r.revision=g.revision AND r.kind='group' WHERE g.workspace_id=$1 AND COALESCE(r.snapshot->>'archived','false')='false'`, ws)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		var rev int64
		var raw []byte
		if err = rows.Scan(&id, &name, &rev, &raw); err != nil {
			return nil, nil, err
		}
		var g Group
		key := strings.ToLower(strings.TrimSpace(name))
		if json.Unmarshal(raw, &g) != nil || id == "" || key == "" || groups[key].ID != "" {
			return nil, nil, errConflict
		}
		g.ID = id
		g.Name = name
		g.Revision = rev
		groups[key] = g
	}
	return bots, groups, rows.Err()
}
func teamChanges(m v1TeamManifest, bots map[string]Bot, groups map[string]Group) ([]v1TeamChange, error) {
	out := []v1TeamChange{}
	for _, x := range m.Agents {
		old, ok := bots[x.Nickname]
		if !ok {
			out = append(out, v1TeamChange{Resource: "agent", Key: x.Nickname, Action: "create"})
			continue
		}
		f := []string{}
		if old.Name != x.Name {
			f = append(f, "name")
		}
		if old.Role != x.Role {
			f = append(f, "role")
		}
		if old.Instructions != x.Instructions {
			f = append(f, "instructions")
		}
		if x.ModelID != "" && old.ModelID != x.ModelID {
			f = append(f, "model_id")
		}
		if x.AutonomyMode != "" && old.AutonomyMode != x.AutonomyMode {
			f = append(f, "autonomy_mode")
		}
		if len(f) > 0 {
			out = append(out, v1TeamChange{Resource: "agent", Key: x.Nickname, Action: "update", ID: old.ID, ExpectedRevision: old.Revision, Fields: f})
		}
	}
	idToNick := map[string]string{}
	for nick, b := range bots {
		idToNick[b.ID] = nick
	}
	groupNameByID := map[string]string{}
	for _, g := range groups {
		groupNameByID[g.ID] = g.Name
	}
	for _, x := range m.Groups {
		old, ok := groups[strings.ToLower(x.Name)]
		// v1 must preserve the original conflict behavior for nested teams.
		if m.Version == 1 && ok && old.ParentID != nil && strings.TrimSpace(*old.ParentID) != "" {
			return nil, errConflict
		}
		if !ok {
			out = append(out, v1TeamChange{Resource: "group", Key: x.Name, Action: "create"})
			continue
		}
		f := []string{}
		kind := old.Kind
		if kind == "" {
			kind = "team"
		}
		if kind != x.Kind {
			f = append(f, "kind")
		}
		if old.Context != x.Context {
			f = append(f, "context")
		}
		oldParent := ""
		if old.ParentID != nil && strings.TrimSpace(*old.ParentID) != "" {
			resolved, ok := groupNameByID[*old.ParentID]
			if !ok {
				return nil, errConflict
			}
			oldParent = resolved
		}
		if !strings.EqualFold(oldParent, x.Parent) {
			f = append(f, "parent")
		}
		members := make([]string, 0, len(old.Members))
		for _, id := range old.Members {
			nick, ok := idToNick[id]
			if !ok {
				return nil, errConflict
			}
			members = append(members, nick)
		}
		sort.Strings(members)
		if strings.Join(members, "\x00") != strings.Join(x.Members, "\x00") {
			f = append(f, "members")
		}
		if len(f) > 0 {
			out = append(out, v1TeamChange{Resource: "group", Key: x.Name, Action: "update", ID: old.ID, ExpectedRevision: old.Revision, Fields: f})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Resource != out[j].Resource {
			return out[i].Resource < out[j].Resource
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}
func applyTeamBotTx(ctx context.Context, tx pgx.Tx, ws, actorID string, current map[string]Bot, s v1TeamAgent) (Bot, error) {
	b, exists := current[s.Nickname]
	if !exists {
		b = Bot{ID: newID("bot"), Nickname: s.Nickname, Status: "active", ProviderID: providers.ProviderCiattoAI, ProviderAccountID: "default", AutonomyMode: providers.AutonomyAutonomous, Personality: []string{}, Capabilities: []string{}, Responsibilities: []string{}, BackupModels: []providers.BackupModel{}, Revision: 1}
	}
	b.Name = s.Name
	b.Role = s.Role
	b.Instructions = s.Instructions
	if s.ModelID != "" {
		b.ModelID = s.ModelID
	}
	if s.AutonomyMode != "" {
		b.AutonomyMode = s.AutonomyMode
	}
	if err := validateBot(&b); err != nil {
		return b, err
	}
	if !exists {
		caps, _ := json.Marshal(b.Capabilities)
		resp, _ := json.Marshal(b.Responsibilities)
		backups, _ := json.Marshal(b.BackupModels)
		_, err := tx.Exec(ctx, `INSERT INTO bots(workspace_id,id,name,nickname,role,instructions,memory,status,capabilities,responsibilities,provider_id,provider_account_id,model_id,reasoning_effort,backup_models,autonomy_mode,workspace_dir,runner_id,folder_id,avatar_color,hidden) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21)`, ws, b.ID, b.Name, b.Nickname, b.Role, b.Instructions, b.Memory, b.Status, caps, resp, b.ProviderID, b.ProviderAccountID, b.ModelID, b.ReasoningEffort, backups, b.AutonomyMode, b.WorkspaceDir, b.RunnerID, b.FolderID, b.AvatarColor, b.Hidden)
		if err != nil {
			return b, err
		}
	} else {
		tag, err := tx.Exec(ctx, `UPDATE bots SET name=$3,role=$4,instructions=$5,model_id=$6,autonomy_mode=$7,revision=revision+1,updated_at=now() WHERE workspace_id=$1 AND id=$2 AND revision=$8`, ws, b.ID, b.Name, b.Role, b.Instructions, b.ModelID, b.AutonomyMode, b.Revision)
		if err != nil || tag.RowsAffected() != 1 {
			return b, errConflict
		}
		b.Revision++
	}
	if _, err := tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'team.agent.applied',$3,$4)`, ws, actorID, b.ID, b.Revision); err != nil {
		return b, err
	}
	snap, _ := json.Marshal(b)
	if _, err := tx.Exec(ctx, `INSERT INTO bot_revisions(workspace_id,resource_id,revision,kind,snapshot) VALUES($1,$2,$3,'bot',$4)`, ws, b.ID, b.Revision, snap); err != nil {
		return b, err
	}
	return b, nil
}
func applyTeamGroupTx(ctx context.Context, tx pgx.Tx, ws, actorID string, current map[string]Group, botIDs, groupIDs map[string]string, s v1TeamGroup) (Group, error) {
	key := strings.ToLower(s.Name)
	g, exists := current[key]
	if !exists {
		g = Group{ID: newID("group"), Revision: 1}
	}
	g.Name = s.Name
	g.Kind = s.Kind
	g.Context = s.Context
	g.ParentID = nil
	if s.Parent != "" {
		parentID := groupIDs[strings.ToLower(s.Parent)]
		if parentID == "" || parentID == g.ID {
			return g, errInvalid
		}
		g.ParentID = &parentID
	}
	g.Members = make([]string, 0, len(s.Members))
	for _, nick := range s.Members {
		id := botIDs[nick]
		if id == "" {
			return g, errInvalid
		}
		g.Members = append(g.Members, id)
	}
	members, _ := json.Marshal(g.Members)
	if !exists {
		if _, err := tx.Exec(ctx, `INSERT INTO bot_groups(workspace_id,id,name,context,members) VALUES($1,$2,$3,$4,$5)`, ws, g.ID, g.Name, g.Context, members); err != nil {
			return g, err
		}
	} else {
		tag, err := tx.Exec(ctx, `UPDATE bot_groups SET name=$3,context=$4,members=$5,revision=revision+1 WHERE workspace_id=$1 AND id=$2 AND revision=$6`, ws, g.ID, g.Name, g.Context, members, g.Revision)
		if err != nil || tag.RowsAffected() != 1 {
			return g, errConflict
		}
		g.Revision++
	}
	if _, err := tx.Exec(ctx, `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id,revision) VALUES($1,$2,'team.group.applied',$3,$4)`, ws, actorID, g.ID, g.Revision); err != nil {
		return g, err
	}
	snap, _ := json.Marshal(g)
	if _, err := tx.Exec(ctx, `INSERT INTO bot_revisions(workspace_id,resource_id,revision,kind,snapshot) VALUES($1,$2,$3,'group',$4)`, ws, g.ID, g.Revision, snap); err != nil {
		return g, err
	}
	return g, nil
}
func (a *application) v1TeamApplyHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	if who.role != "owner" {
		writeError(w, http.StatusForbidden, "OWNER_REQUIRED", "Apenas owner pode aplicar manifesto de equipe.")
		return
	}
	var in v1TeamApplyRequest
	if readBody(w, r, &in) != nil || validateV1TeamManifest(&in.Manifest) != nil {
		apiError(w, errInvalid)
		return
	}
	hash := canonicalTeamManifestHash(in.Manifest)
	if !strings.EqualFold(strings.TrimSpace(in.ManifestSHA256), hash) {
		writeError(w, http.StatusBadRequest, "TEAM_MANIFEST_HASH_MISMATCH", "O hash canônico do manifesto não confere.")
		return
	}
	tx, err := a.db.pool.Begin(r.Context())
	if err != nil {
		apiError(w, err)
		return
	}
	defer tx.Rollback(r.Context())
	if _, err = tx.Exec(r.Context(), `SELECT id FROM bot_workspaces WHERE id=$1 FOR UPDATE`, who.workspace); err != nil {
		apiError(w, err)
		return
	}
	bots, groups, err := teamSnapshotTx(r.Context(), tx, who.workspace)
	if err != nil {
		apiError(w, err)
		return
	}
	changes, err := teamChanges(in.Manifest, bots, groups)
	if err != nil {
		apiError(w, err)
		return
	}
	newBots, newGroups := 0, 0
	for _, c := range changes {
		if c.Action != "create" {
			continue
		}
		if c.Resource == "agent" {
			newBots++
		} else if c.Resource == "group" {
			newGroups++
		}
	}
	if len(bots)+newBots > 100 || len(groups)+newGroups > 100 {
		apiError(w, errInvalid)
		return
	}
	planRaw, _ := json.Marshal(changes)
	keySum := sha256.Sum256(append([]byte(hash+"\n"), planRaw...))
	idem := hex.EncodeToString(keySum[:])
	if !in.DryRun && len(changes) == 0 {
		var prior []byte
		if e := tx.QueryRow(r.Context(), `SELECT result FROM bot_team_applies WHERE workspace_id=$1 AND manifest_sha256=$2 ORDER BY created_at DESC,id DESC LIMIT 1`, who.workspace, hash).Scan(&prior); e == nil {
			_ = tx.Rollback(r.Context())
			w.Header().Set("X-Idempotent-Replay", "true")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(prior)
			return
		} else if !errors.Is(e, pgx.ErrNoRows) {
			apiError(w, e)
			return
		}
	}
	if in.DryRun {
		_ = tx.Rollback(r.Context())
		status := "drift"
		if len(changes) == 0 {
			status = "in_sync"
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": status, "manifest_sha256": hash, "dry_run": true, "changes": changes, "idempotency_key": idem})
		return
	}
	var prior []byte
	if err = tx.QueryRow(r.Context(), `SELECT result FROM bot_team_applies WHERE workspace_id=$1 AND idempotency_key=$2`, who.workspace, idem).Scan(&prior); err == nil {
		_ = tx.Rollback(r.Context())
		w.Header().Set("X-Idempotent-Replay", "true")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(prior)
		return
	} else if !errors.Is(err, pgx.ErrNoRows) {
		apiError(w, err)
		return
	}
	changed := map[string]bool{}
	for _, c := range changes {
		changed[c.Resource+"\x00"+c.Key] = true
	}
	botIDs := map[string]string{}
	for nick, b := range bots {
		botIDs[nick] = b.ID
	}
	for _, s := range in.Manifest.Agents {
		if !changed["agent\x00"+s.Nickname] {
			continue
		}
		b, e := applyTeamBotTx(r.Context(), tx, who.workspace, who.subject, bots, s)
		if e != nil {
			apiError(w, e)
			return
		}
		botIDs[s.Nickname], bots[s.Nickname] = b.ID, b
	}
	groupIDs := map[string]string{}
	for key, g := range groups {
		groupIDs[key] = g.ID
	}
	applyGroups := func(kind string) error {
		for _, spec := range in.Manifest.Groups {
			if spec.Kind != kind || !changed["group\x00"+spec.Name] {
				continue
			}
			g, e := applyTeamGroupTx(r.Context(), tx, who.workspace, who.subject, groups, botIDs, groupIDs, spec)
			if e != nil {
				return e
			}
			key := strings.ToLower(spec.Name)
			groups[key], groupIDs[key] = g, g.ID
		}
		return nil
	}
	if e := applyGroups("sector"); e != nil {
		apiError(w, e)
		return
	}
	if e := applyGroups("team"); e != nil {
		apiError(w, e)
		return
	}
	receipt := v1TeamApplyReceipt{ID: newID("teamapply"), ManifestSHA256: hash, IdempotencyKey: idem, Applied: len(changes) > 0, Changes: changes, CreatedAt: time.Now().UTC()}
	unsigned, _ := json.Marshal(receipt)
	sum := sha256.Sum256(unsigned)
	receipt.ReceiptSHA256 = hex.EncodeToString(sum[:])
	result, _ := json.Marshal(map[string]any{"status": "applied", "receipt": receipt})
	if _, err = tx.Exec(r.Context(), `INSERT INTO bot_team_applies(workspace_id,id,manifest_sha256,idempotency_key,receipt_sha256,result,applied_by) VALUES($1,$2,$3,$4,$5,$6,$7)`, who.workspace, receipt.ID, hash, idem, receipt.ReceiptSHA256, result, who.subject); err != nil {
		apiError(w, err)
		return
	}
	if _, err = tx.Exec(r.Context(), `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'team.applied',$3)`, who.workspace, who.subject, receipt.ID); err != nil {
		apiError(w, err)
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		apiError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(result)
}
