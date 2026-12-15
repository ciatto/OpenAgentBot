package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"strings"
	"time"
)

type personalityDefinition struct {
	ID          string  `json:"id"`
	Label       string  `json:"label"`
	Description string  `json:"description"`
	Style       string  `json:"style"`
	Energy      float64 `json:"energy"`
}

//go:embed personalities.json
var personalityJSON []byte
var personalityCatalog = func() []personalityDefinition {
	var out []personalityDefinition
	if err := json.Unmarshal(personalityJSON, &out); err != nil {
		panic(err)
	}
	return out
}()

func validPersonality(ids []string) bool {
	if len(ids) > 3 {
		return false
	}
	seen := map[string]bool{}
	for _, id := range ids {
		found := false
		for _, p := range personalityCatalog {
			if p.ID == id {
				found = true
				break
			}
		}
		if !found || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func personalityPrompt(bot Bot) string {
	ids := bot.Personality
	if len(ids) == 0 {
		if bot.ID == "ciatto" {
			ids = []string{"acolhedor"}
		} else {
			ids = []string{"curioso"}
		}
	}
	var traits []string
	for _, id := range ids {
		for _, p := range personalityCatalog {
			if p.ID == id {
				traits = append(traits, p.Label+": "+p.Description)
			}
		}
	}
	return "\nPersonalidade de comunicação e expressão: " + strings.Join(traits, "; ") + ". Use esses traços de forma leve, coerente com as instruções e o contexto. A personalidade não muda capacidades, permissões ou critérios de veracidade. Não narre gestos do mascote como ações reais."
}

func validExpression(value string) bool {
	switch value {
	case "smiling", "winking", "curious", "idea", "confident", "grateful", "supportive", "surprised":
		return true
	}
	return false
}

func (a *application) emitCompanion(ctx context.Context, t task, expression string) error {
	if !validExpression(expression) {
		return errInvalid
	}
	tx, e := a.db.pool.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	var id string
	if e = tx.QueryRow(ctx, "SELECT id FROM bot_tasks WHERE workspace_id=$1 AND id=$2 AND bot_id=$3 AND revision=$4 AND status='running' AND lease_until>now() FOR UPDATE", t.Workspace, t.ID, t.BotID, t.Revision).Scan(&id); e != nil {
		return errConflict
	}
	e = emit(ctx, tx, t.Workspace, t.Channel, "companion", map[string]any{"id": newID("cue"), "bot_id": t.BotID, "channel_id": t.Channel, "expression": expression, "at": time.Now().UTC(), "duration_ms": 6500})
	if e != nil {
		return e
	}
	return tx.Commit(ctx)
}
