# OpenAgentBot · base OpenMausBot

Branch de desenvolvimento baseada no fork público [ciatto/AgentBot](https://github.com/ciatto/AgentBot), derivado de [OpenMausBot](https://github.com/milind-soni/OpenMausBot). Base inicial: `868cb19fb53c9cb316affc0347d52d050b164be8`. O histórico, a licença Apache-2.0 e os avisos de terceiros permanecem no repositório. Os workflows originais ficam em `upstream-github/workflows/` apenas para consulta, fora do diretório executado pelo GitHub.

## Evolução

- Começar pelo executor Rust First, atrás de opção desativada por padrão. Preservar interface, provedores, MCP, autorizações, persistência e caminho de volta.
- Alvo: 100 mil agentes com trabalho simultâneo e sustentado no cluster. Separar executando, esperando e enfileirados; medir RAM, CPU, disco e tamanho do artefato. A meta não é um resultado já demonstrado.
- Manter `ciatto/AgentBot` como origem para sincronização. Integrar atualizações em branch de revisão, preservar as customizações e verificar paridade das funções antes de trocar a versão padrão.
- Usar o [fluxo CIATTO de scanners](https://github.com/ciatto/ciatto-operating-model/issues/92) em modo defensivo: análise estática, dependências e segredos. Fixar a revisão e registrar evidência. O autofix deve produzir alterações pequenas e revisáveis, sem merge/deploy automático. Não usar GitHub Actions.

Branch de desenvolvimento, sem mudança na main ou na produção.
