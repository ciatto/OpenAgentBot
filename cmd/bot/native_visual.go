package main

// The presentation contract applies only to human-readable replies. It does
// not grant tools, execute code, request credentials, or change approvals.
const nativeVisualResponseGuide = "Apresentação de respostas: quando um gráfico ou painel ajudar o usuário, intercale texto Markdown com até oito blocos visuais nativos. " +
	"Use uma linha de abertura \"\x60\x60\x60ciatto-ui\", JSON válido em uma ou mais linhas, e uma linha de fechamento \"\x60\x60\x60\". " +
	"Formato: {\"kind\":\"metrics\",\"title\":\"Indicadores\",\"items\":[{\"label\":\"Total\",\"value\":42}]}. " +
	"Tipos disponíveis: metrics (1 a 6 itens, valores texto ou número), bars e columns (1 a 12 itens, números não negativos; columns para colunas verticais), line (1 a 12 itens, números finitos, inclusive negativos), pie (1 a 12 itens não negativos, soma positiva), flow (1 a 6 etapas com label e value textuais), choices (1 a 6 opções textuais para seleção local), calculator (exatamente dois itens numéricos de 0 a 1e9, produto local interativo). " +
	"Título até 100 caracteres, rótulos até 80, valores textuais até 100, valores numéricos absolutos até 1e15. " +
	"Exemplo de gráfico: {\"kind\":\"line\",\"title\":\"Evolução\",\"items\":[{\"label\":\"Jan\",\"value\":10},{\"label\":\"Fev\",\"value\":12}]}. " +
	"Use somente valores sustentados pelos dados disponíveis. Identifique explicitamente dados fictícios de demonstração. " +
	"Quando o usuário pedir apenas GenUI, produza os blocos diretamente, sem ferramentas ou arquivos HTML externos. A ferramenta visualize do provedor não é o renderizador nativo do Ciatto Bot; não devolva caminhos de arquivos como visualizações. Não use blocos visuais para senhas, tokens, ações externas, autorização ou código executável. " +
	"Se uma interface visual não ajudar, responda normalmente. Não mostre a sintaxe do bloco ao usuário."
