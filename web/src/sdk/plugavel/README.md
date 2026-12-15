# Plugável — contrato de apresentação (interno)

Módulo TypeScript sem dependências de React ou transporte. Reúne identificação
do gateway, validação de destino OAuth e interpretação de estados de retorno.
Não é ainda um SDK oficial publicado; não gerencia credenciais, sessões ou
execução de ferramentas. Os produtos consumidores mantêm o transporte e a
autorização no backend próprio. O retorno connected nunca comprova sozinho
que uma conta está autorizada: consulte o catálogo do workspace.
