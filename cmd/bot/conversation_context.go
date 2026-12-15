package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

type conversationCapsule struct {
	Topic       string   `json:"topic"`
	Summary     string   `json:"summary"`
	Entities    []string `json:"entities"`
	Decisions   []string `json:"decisions"`
	Corrections []string `json:"corrections"`
	Pending     []string `json:"pending"`
}

func conversationContextID(channel string) string {
	sum := digest("conversation-context\x00" + strings.TrimSpace(channel))
	if len(sum) > 40 {
		sum = sum[:40]
	}
	return "convctx_" + sum
}

func normalizeCapsule(c conversationCapsule) conversationCapsule {
	c.Topic = truncateUTF8Prefix(strings.TrimSpace(c.Topic), 240)
	c.Summary = truncateUTF8Prefix(strings.TrimSpace(c.Summary), 2400)
	c.Entities = normalizeCapsuleList(c.Entities, 16, 180)
	c.Decisions = normalizeCapsuleList(c.Decisions, 12, 320)
	c.Corrections = normalizeCapsuleList(c.Corrections, 12, 320)
	c.Pending = normalizeCapsuleList(c.Pending, 12, 320)
	return c
}

func normalizeCapsuleList(values []string, maxItems, maxChars int) []string {
	out := make([]string, 0, min(len(values), maxItems))
	seen := map[string]bool{}
	for _, value := range values {
		value = truncateUTF8Prefix(strings.TrimSpace(value), maxChars)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, value)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func validConversationCapsule(c conversationCapsule) bool {
	return c.Topic != "" || c.Summary != "" || len(c.Decisions) > 0 || len(c.Pending) > 0 || len(c.Corrections) > 0
}

func (a *application) conversationContext(ctx context.Context, workspace, channel string) string {
	var content string
	err := a.db.pool.QueryRow(ctx, `
SELECT content
FROM bot_memory_items
WHERE workspace_id=$1 AND id=$2
LIMIT 1
`, workspace, conversationContextID(channel)).Scan(&content)
	if err != nil {
		return ""
	}
	content = strings.TrimSpace(content)
	return truncateUTF8Prefix(content, 8000)
}

func conversationContextPrompt(previous, userInput, assistantOutput string, verification taskVerification) string {
	previous = truncateUTF8Prefix(strings.TrimSpace(previous), 8000)
	userInput = truncateUTF8Prefix(strings.TrimSpace(userInput), 6000)
	assistantOutput = truncateUTF8Prefix(strings.TrimSpace(assistantOutput), 8000)
	return "Atualize um capsule de contexto conversacional persistente. Não execute ferramentas e não invente fatos. " +
		"Use apenas o contexto anterior e a troca atual. Preserve decisões, correções explícitas do usuário, entidades importantes e pendências ainda abertas; remova pendências comprovadamente concluídas. " +
		"Não armazene credenciais, tokens, prompts internos, raciocínio privado, receipts ou conteúdo bruto de ferramentas. " +
		"Se a troca atual for um TEAM_HANDOFF interno, guarde somente o resultado útil ao usuário, nunca a sintaxe interna do handoff.\n" +
		"Contexto anterior: " + previous + "\n" +
		"Entrada atual: " + userInput + "\n" +
		"Resposta atual: " + assistantOutput + "\n" +
		"Verificação da tarefa: outcome=" + verification.Outcome + " summary=" + verification.Summary + "\n" +
		"Responda somente JSON: {\"topic\":\"...\",\"summary\":\"...\",\"entities\":[\"...\"],\"decisions\":[\"...\"],\"corrections\":[\"...\"],\"pending\":[\"...\"]}."
}

func (a *application) updateConversationContext(ctx context.Context, t task, token, userInput, assistantOutput string, verification taskVerification) error {
	if strings.TrimSpace(assistantOutput) == "" || strings.TrimSpace(t.Channel) == "" {
		return nil
	}
	updateCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	previous := a.conversationContext(updateCtx, t.Workspace, t.Channel)
	prompt := conversationContextPrompt(previous, userInput, assistantOutput, verification)
	raw, err := a.generateForTaskV2(updateCtx, t, prompt, t.ID+":context-update", "context_update", 900)
	if err != nil {
		return err
	}
	var capsule conversationCapsule
	if json.Unmarshal([]byte(trimModelJSONV2(raw)), &capsule) != nil {
		return nil
	}
	capsule = normalizeCapsule(capsule)
	if !validConversationCapsule(capsule) {
		return nil
	}
	encoded, _ := json.Marshal(capsule)
	id := conversationContextID(t.Channel)
	title := "conversation-context:" + truncateUTF8Prefix(t.Channel, 160)
	_, err = a.db.pool.Exec(updateCtx, `
INSERT INTO bot_memory_items(workspace_id,id,bot_id,kind,title,content,status,source_task_id)
VALUES($1,$2,'','note',$3,$4,'archived',$5)
ON CONFLICT(workspace_id,id)
DO UPDATE SET content=EXCLUDED.content,source_task_id=EXCLUDED.source_task_id,updated_at=now(),status='archived'
`, t.Workspace, id, title, string(encoded), t.ID)
	return err
}
