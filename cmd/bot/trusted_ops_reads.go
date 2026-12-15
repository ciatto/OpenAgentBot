package main

// Exact read contracts audited in the canonical Ciatto Ops implementation.
// Never infer safety from a prefix, model assertion or third-party annotation.
// Generic invocation, shell execution and service HTTP requests stay effectful.
func canonicalOpsReadTool(name string) bool {
	switch name {
	case "ops.status", "ops.capability_pack", "ops.capability_search", "ops.capability_get", "ops.recipe_plan", "ops.describe_tool", "ops.invoke_read",
		"github.list_repos", "github.get_repo", "github.list_pull_requests", "github.get_pull_request", "github.list_issues", "github.get_issue",
		"github.list_workflow_runs", "github.get_workflow_run", "github.get_file_contents", "github.list_commits", "github.get_commit", "github.list_branches", "github.get_tree",
		"github.search_code", "github.search_repositories", "github.search_issues", "github.list_issue_comments",
		"commander.list_targets", "commander.dev_doctor":
		return true
	case "coolify.get_application", "coolify.application_deployments", "coolify.get_deployment":
		return true
	}
	return false
}

func knownReadRecoveryGuidance() string {
	return "\nRECUPERAÇÃO DE LEITURAS: status unknown significa resultado sem confirmação, não prova mutação. ops.invoke_read na conexão canônica Ciatto Ops aceita somente leituras; o executor valida conexão, ferramenta e permissões. " +
		"Uma falha antiga dessa interface não impede uma nova consulta de leitura que o pedido atual autorize e cujo destino esteja definido. Não é necessário recuperar os argumentos antigos para iniciar essa nova consulta; não invente resultado para a antiga. " +
		"DESCOBERTA OPS: preferred_tools retornados pela busca são nomes de operações encontradas, não novas ferramentas ou permissões. No perfil core, use apenas plugin_id/tool realmente concedidos: ops.describe_tool para obter o schema do nome exato encontrado, e ops.invoke_read para executá-lo quando read_only=true; ops.invoke continua sujeito às políticas de escrita. Sem nome exato, pesquise primeiro com ops.capability_search; não adivinhe variantes de nomes em describe_tool. Reutilize pistas pertinentes; se nenhum candidato cobrir a operação necessária, refine a consulta por capacidade sem repetir a mesma busca. Ao delegar, preserve essa descoberta de leitura em vez de restringir o especialista a descrever nomes desconhecidos. " +
		"Para operações com possível mutação, mantenha reconciliação antes de repetir; não use nova tarefa para contornar um efeito incerto nem afrouxe grants, deny/confirm ou budgets. Não execute uma chamada se seu destino atual ou autorização estiverem indefinidos.\n"
}
