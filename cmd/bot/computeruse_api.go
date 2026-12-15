package main

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/ciatto/OpenAgentBot/internal/computeruse"
	"github.com/ciatto/OpenAgentBot/internal/runner"
)

func (a *application) computerStatusHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))
	if runnerID != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{"op": "status"})
		if batch, err := a.runners.dispatch(r.Context(), runnerID, runner.JobAssignment{
			Kind: "computer_action", WorkspaceID: who.workspace, Text: string(raw),
		}, nil); err == nil && len(batch.Data) > 0 {
			writeRunnerJSON(w, batch.Data)
			return
		}
	}
	if a.computer == nil {
		writeJSON(w, http.StatusOK, computeruse.Status{Supported: false})
		return
	}
	writeJSON(w, http.StatusOK, a.computer.Status(r.Context()))
}

func (a *application) computerScreenshotHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	runnerID := strings.TrimSpace(r.URL.Query().Get("runner_id"))
	if runnerID != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{"op": "screenshot"})
		batch, err := a.runners.dispatch(r.Context(), runnerID, runner.JobAssignment{
			Kind: "computer_action", WorkspaceID: who.workspace, Text: string(raw),
		}, nil)
		if err != nil {
			writeError(w, http.StatusBadGateway, "RUNNER_FAILED", err.Error())
			return
		}
		writeRunnerJSON(w, batch.Data)
		return
	}
	if a.computer == nil {
		writeError(w, http.StatusBadRequest, "COMPUTER_UNAVAILABLE", "Computer use indisponível.")
		return
	}
	shot, err := a.computer.Screenshot(r.Context())
	if err != nil {
		writeError(w, http.StatusBadRequest, "SCREENSHOT_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, shot)
}

func (a *application) computerActionHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var in struct {
		RunnerID string `json:"runner_id"`
		computeruse.ActionRequest
	}
	if err := readBody(w, r, &in); err != nil {
		apiError(w, errInvalid)
		return
	}
	_, _ = a.db.pool.Exec(r.Context(), `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,$3,$4)`,
		who.workspace, who.subject, "computer."+in.Action, in.AppName)

	if strings.TrimSpace(in.RunnerID) != "" && a.runners != nil {
		raw, _ := json.Marshal(map[string]any{"op": "action", "request": in.ActionRequest})
		batch, err := a.runners.dispatch(r.Context(), strings.TrimSpace(in.RunnerID), runner.JobAssignment{
			Kind: "computer_action", WorkspaceID: who.workspace, Text: string(raw),
		}, nil)
		if err != nil {
			writeError(w, http.StatusBadGateway, "RUNNER_FAILED", err.Error())
			return
		}
		writeRunnerJSON(w, batch.Data)
		return
	}
	if a.computer == nil {
		writeError(w, http.StatusBadRequest, "COMPUTER_UNAVAILABLE", "Computer use indisponível.")
		return
	}
	res, err := a.computer.PerformAction(r.Context(), in.ActionRequest)
	if err != nil {
		writeError(w, http.StatusBadRequest, "COMPUTER_ACTION_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (a *application) computerWindowsHTTP(w http.ResponseWriter, r *http.Request, _ actor) {
	if a.computer == nil {
		writeJSON(w, http.StatusOK, map[string]any{"windows": []any{}})
		return
	}
	list, err := a.computer.ListWindows(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"windows": []any{}, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"windows": list})
}

func (a *application) computerPermissionsGetHTTP(w http.ResponseWriter, _ *http.Request, _ actor) {
	if a.computer == nil {
		writeJSON(w, http.StatusOK, map[string]any{"policy": computeruse.DefaultPermissionPolicy()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"policy": a.computer.Policy()})
}

func (a *application) computerPermissionsSaveHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	var pol computeruse.PermissionPolicy
	if err := readBody(w, r, &pol); err != nil {
		apiError(w, errInvalid)
		return
	}
	if a.computer != nil {
		a.computer.SetPolicy(pol)
	}
	_, _ = a.db.pool.Exec(r.Context(), `INSERT INTO bot_audit(workspace_id,actor_id,action,resource_id) VALUES($1,$2,'computer.policy.updated','')`,
		who.workspace, who.subject)
	writeJSON(w, http.StatusOK, map[string]any{"policy": pol})
}
