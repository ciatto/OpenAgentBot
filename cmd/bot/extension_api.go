package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

type extensionTab struct {
	TabID    int    `json:"tab_id"`
	WindowID int    `json:"window_id"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	Active   bool   `json:"active"`
	IsX      bool   `json:"is_x"`
}

type extensionCommand struct {
	ID        string    `json:"id"`
	TabID     int       `json:"tab_id"`
	Action    string    `json:"action"` // read_dom | click | type | eval | navigate | x_read_feed | x_read_thread | x_draft_reply
	Selector  string    `json:"selector,omitempty"`
	Text      string    `json:"text,omitempty"`
	URL       string    `json:"url,omitempty"`
	Script    string    `json:"script,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type extensionCommandResult struct {
	CommandID string          `json:"command_id"`
	OK        bool            `json:"ok"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     string          `json:"error,omitempty"`
	DoneAt    time.Time       `json:"done_at"`
}

type extensionWorkspaceState struct {
	ExtensionID string
	BrowserName string
	Version     string
	ConnectedAt time.Time
	UpdatedAt   time.Time
	Tabs        []extensionTab
	Queue       []extensionCommand
	Waiters     map[string]chan extensionCommandResult
	Results     map[string]extensionCommandResult
}

type extensionHub struct {
	mu   sync.Mutex
	byWS map[string]*extensionWorkspaceState
}

func newExtensionHub() *extensionHub {
	return &extensionHub{byWS: make(map[string]*extensionWorkspaceState)}
}

func (a *application) extensionHub() *extensionHub {
	a.extHubOnce.Do(func() {
		a.extHub = newExtensionHub()
	})
	return a.extHub
}

func (h *extensionHub) ensureWS(ws string) *extensionWorkspaceState {
	st, ok := h.byWS[ws]
	if !ok {
		st = &extensionWorkspaceState{
			Waiters: make(map[string]chan extensionCommandResult),
			Results: make(map[string]extensionCommandResult),
		}
		h.byWS[ws] = st
	}
	return st
}

func (h *extensionHub) MarkConnected(ws, extID, browserName, ver string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.ensureWS(ws)
	st.ExtensionID = extID
	if browserName != "" {
		st.BrowserName = browserName
	}
	if ver != "" {
		st.Version = ver
	}
	st.ConnectedAt = time.Now().UTC()
	st.UpdatedAt = st.ConnectedAt
}

func (h *extensionHub) SetTabs(ws, extID string, tabs []extensionTab) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.ensureWS(ws)
	if st.ExtensionID == "" {
		st.ExtensionID = extID
		st.ConnectedAt = time.Now().UTC()
	}
	st.UpdatedAt = time.Now().UTC()
	cp := make([]extensionTab, len(tabs))
	copy(cp, tabs)
	st.Tabs = cp
}

func (h *extensionHub) Status(ws string) map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.byWS[ws]
	if st == nil || st.ExtensionID == "" {
		return map[string]any{
			"connected": false,
			"tabs":      []extensionTab{},
		}
	}
	cp := make([]extensionTab, len(st.Tabs))
	copy(cp, st.Tabs)
	return map[string]any{
		"connected":    true,
		"extension_id": st.ExtensionID,
		"browser_name": st.BrowserName,
		"version":      st.Version,
		"connected_at": st.ConnectedAt,
		"updated_at":   st.UpdatedAt,
		"tabs":         cp,
		"queued_count": len(st.Queue),
	}
}

func (h *extensionHub) ListTabs(ws string) []extensionTab {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.byWS[ws]
	if st == nil {
		return []extensionTab{}
	}
	cp := make([]extensionTab, len(st.Tabs))
	copy(cp, st.Tabs)
	return cp
}

func (h *extensionHub) Enqueue(ws string, cmd extensionCommand) extensionCommand {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.ensureWS(ws)
	if cmd.ID == "" {
		cmd.ID = newID("xcmd")
	}
	cmd.CreatedAt = time.Now().UTC()
	st.Queue = append(st.Queue, cmd)
	st.Waiters[cmd.ID] = make(chan extensionCommandResult, 1)
	return cmd
}

func (h *extensionHub) Poll(ws string) []extensionCommand {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.byWS[ws]
	if st == nil || len(st.Queue) == 0 {
		return []extensionCommand{}
	}
	out := st.Queue
	st.Queue = nil
	return out
}

func (h *extensionHub) Complete(ws string, res extensionCommandResult) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.ensureWS(ws)
	res.DoneAt = time.Now().UTC()
	st.Results[res.CommandID] = res
	if len(st.Results) > 200 {
		for k := range st.Results {
			if k != res.CommandID {
				delete(st.Results, k)
				break
			}
		}
	}
	if ch, ok := st.Waiters[res.CommandID]; ok {
		select {
		case ch <- res:
		default:
		}
		delete(st.Waiters, res.CommandID)
	}
}

func (h *extensionHub) EnqueueAndWait(ctx context.Context, ws string, cmd extensionCommand, timeout time.Duration) (extensionCommandResult, bool, error) {
	queued := h.Enqueue(ws, cmd)
	h.mu.Lock()
	ch := h.byWS[ws].Waiters[queued.ID]
	h.mu.Unlock()
	if timeout <= 0 {
		return extensionCommandResult{CommandID: queued.ID}, false, nil
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		if !res.OK && res.Error != "" {
			return res, true, errors.New(res.Error)
		}
		return res, true, nil
	case <-timer.C:
		return extensionCommandResult{CommandID: queued.ID}, false, nil
	case <-ctx.Done():
		return extensionCommandResult{CommandID: queued.ID}, false, ctx.Err()
	}
}

func (a *application) authenticateExtension(r *http.Request) (workspaceID, extID string, ok bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if len(hdr) <= 7 || !strings.EqualFold(hdr[:7], "Bearer ") {
		return "", "", false
	}
	token := strings.TrimSpace(hdr[7:])
	if token == "" {
		return "", "", false
	}
	err := a.db.pool.QueryRow(r.Context(), `
SELECT workspace_id,id FROM bot_pairing_invites
WHERE kind='extension' AND token_hash=$1`, hashRunnerToken(token)).Scan(&workspaceID, &extID)
	if err != nil {
		return "", "", false
	}
	return workspaceID, extID, true
}

func (a *application) extensionConnectHTTP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code        string `json:"code"`
		BrowserName string `json:"browser_name"`
		Version     string `json:"version"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	res, err := a.claimPairingCode(r.Context(), in.Code, strings.TrimSpace(in.BrowserName))
	if err != nil {
		writeError(w, http.StatusBadRequest, "EXTENSION_PAIRING_FAILED", err.Error())
		return
	}
	if res["kind"] != "extension" {
		writeError(w, http.StatusBadRequest, "INVALID_INVITE_KIND", "Código de convite não é do tipo extension.")
		return
	}
	ws, _ := res["workspace_id"].(string)
	extID, _ := res["extension_id"].(string)
	a.extensionHub().MarkConnected(ws, extID, strings.TrimSpace(in.BrowserName), strings.TrimSpace(in.Version))
	writeJSON(w, http.StatusOK, res)
}

func (a *application) extensionTabsPostHTTP(w http.ResponseWriter, r *http.Request) {
	ws, extID, ok := a.authenticateExtension(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "EXTENSION_UNAUTHORIZED", "Token de extensão inválido.")
		return
	}
	var in struct {
		Tabs []extensionTab `json:"tabs"`
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	for i := range in.Tabs {
		u := strings.ToLower(in.Tabs[i].URL)
		in.Tabs[i].IsX = strings.Contains(u, "//x.com/") || strings.Contains(u, "//twitter.com/") || strings.HasSuffix(u, "//x.com") || strings.HasSuffix(u, "//twitter.com")
	}
	a.extensionHub().SetTabs(ws, extID, in.Tabs)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "synced": len(in.Tabs)})
}

func (a *application) extensionTabsGetHTTP(w http.ResponseWriter, r *http.Request) {
	if who, err := a.authenticate(r); err == nil {
		writeJSON(w, http.StatusOK, a.extensionHub().Status(who.workspace))
		return
	}
	if ws, _, ok := a.authenticateExtension(r); ok {
		writeJSON(w, http.StatusOK, a.extensionHub().Status(ws))
		return
	}
	writeActorError(w, errUnauthorized)
}

func (a *application) extensionCommandsCreateHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		TabID    int    `json:"tab_id"`
		Action   string `json:"action"`
		Selector string `json:"selector"`
		Text     string `json:"text"`
		URL      string `json:"url"`
		Script   string `json:"script"`
		WaitMs   int    `json:"wait_ms"`
	}
	if err := readBody(w, r, &in); err != nil || strings.TrimSpace(in.Action) == "" {
		apiError(w, errInvalid)
		return
	}
	waitDur := time.Duration(0)
	if in.WaitMs > 0 {
		if in.WaitMs > 10000 {
			in.WaitMs = 10000
		}
		waitDur = time.Duration(in.WaitMs) * time.Millisecond
	}
	cmd := extensionCommand{
		TabID:    in.TabID,
		Action:   strings.TrimSpace(in.Action),
		Selector: in.Selector,
		Text:     in.Text,
		URL:      in.URL,
		Script:   in.Script,
	}
	res, completed, err := a.extensionHub().EnqueueAndWait(r.Context(), who.workspace, cmd, waitDur)
	if err != nil {
		writeError(w, http.StatusBadRequest, "EXTENSION_COMMAND_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"command_id": res.CommandID,
		"completed":  completed,
		"result":     res.Result,
	})
}

func (a *application) extensionCommandsPollHTTP(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := a.authenticateExtension(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "EXTENSION_UNAUTHORIZED", "Token de extensão inválido.")
		return
	}
	cmds := a.extensionHub().Poll(ws)
	writeJSON(w, http.StatusOK, map[string]any{"commands": cmds})
}

func (a *application) extensionCommandResultHTTP(w http.ResponseWriter, r *http.Request) {
	ws, _, ok := a.authenticateExtension(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "EXTENSION_UNAUTHORIZED", "Token de extensão inválido.")
		return
	}
	cmdID := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
		Error  string          `json:"error"`
	}
	if err := readBody(w, r, &in); err != nil || cmdID == "" {
		apiError(w, errInvalid)
		return
	}
	a.extensionHub().Complete(ws, extensionCommandResult{
		CommandID: cmdID,
		OK:        in.OK,
		Result:    in.Result,
		Error:     in.Error,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"recorded": true})
}
