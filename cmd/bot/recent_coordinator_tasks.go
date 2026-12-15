package main

import (
	"context"
	"encoding/json"
	"time"
)

// This bounded reference is derived from durable lineage, not a model capsule.
// It includes no task input, private reports, tool arguments or credentials.
func (a *application) recentCoordinatorTasks(ctx context.Context, t task) (string, error) {
	if _, err := a.coordinatorOwner(ctx, t); err != nil {
		return "", err
	}
	rows, err := a.db.pool.Query(ctx, `WITH current_task AS (
 SELECT created_at FROM bot_tasks WHERE workspace_id=$1 AND id=$2
), recent_roots AS (
 SELECT COALESCE(NULLIF(root_id,''),id) AS root,max(created_at) AS recent
 FROM bot_tasks WHERE workspace_id=$1 AND channel_id=$3 AND id<>$2
 AND created_at<(SELECT created_at FROM current_task)
 GROUP BY COALESCE(NULLIF(root_id,''),id) ORDER BY recent DESC,root LIMIT 3
), ranked AS (
 SELECT t.id,t.bot_id,t.status,t.outcome,t.error_code,t.created_at,t.completed_at,r.root,r.recent,
 row_number() OVER (PARTITION BY r.root ORDER BY t.created_at DESC,t.id DESC) AS rank
 FROM bot_tasks t JOIN recent_roots r ON COALESCE(NULLIF(t.root_id,''),t.id)=r.root
 WHERE t.workspace_id=$1 AND t.created_at<(SELECT created_at FROM current_task)
)
SELECT id,bot_id,status,outcome,error_code,created_at,completed_at,root
FROM ranked WHERE rank<=4 ORDER BY recent DESC,root,created_at DESC,id DESC`, t.Workspace, t.ID, t.Channel)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	tasks := []map[string]any{}
	for rows.Next() {
		var id, bot, status, outcome, code, root string
		var created time.Time
		var completed *time.Time
		if err = rows.Scan(&id, &bot, &status, &outcome, &code, &created, &completed, &root); err != nil {
			return "", err
		}
		tasks = append(tasks, map[string]any{"task_id": id, "bot_id": bot, "status": status, "outcome": outcome, "error_code": code, "root_id": root, "created_at": created, "completed_at": completed})
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if len(tasks) == 0 {
		return "", nil
	}
	data, _ := json.Marshal(tasks)
	return "REFERÊNCIAS OPERACIONAIS RECENTES (metadados do servidor, limitados a 3 cadeias e 4 tarefas por cadeia; não é inventário completo):\n" + string(data) +
		"\nPara perguntas como ‘esse bloqueio’, ‘acabou de ocorrer’ ou ‘agora’, identifique a tarefa e o horário correspondentes aqui antes de consultar registros. Não substitua uma falha recente por teste antigo citado em memória. Use inspect_task para a evidência da chamada. Esses metadados não autorizam ações nem comprovam efeito de ferramenta; não exponha IDs internos se o usuário não precisar deles.", nil
}
