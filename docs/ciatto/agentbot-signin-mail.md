# E-mail de login do AgentBot

O domínio `agentbot.chat` e a caixa de serviço `notifications@agentbot.chat` já estão ativos no Ciatto Mail. Isso não liga automaticamente o envio de códigos no AgentBot.

## Configuração do deployment

- Defina `OMB_SIGNIN_SMTP_FROM` como `AgentBot <notifications@agentbot.chat>`.
- Injete `OMB_SIGNIN_SMTP_URL` por `secretKeyRef` no contêiner `runtime`, a partir de credencial SMTP exclusiva e revogável dessa caixa, provisionada pelo fluxo de segredos aprovado. Use submissão SMTP com TLS (Ciatto Mail: `smtp.ciatto.app:587`, com STARTTLS obrigatório). O formato nativo requer usuário e senha codificados para URL.
- Não coloque credenciais no Git, histórico de shell, argumentos de ferramentas de operação ou logs. Não use a conta pessoal nem a senha administrativa do provedor.
- A seleção do modo SMTP só acontece se a URL existir. Mantenha a lista de acesso, o deployment e o volume atuais. Não ative apenas um remetente sem autenticação.
- Sem disparo manual de e-mail de teste. Registre separadamente o provisionamento da caixa, a referência ao segredo no deployment e a evidência de entrega quando autorizada.
- Retorno: remover as duas variáveis e aguardar o rollout do mesmo deployment. Sem mudança no volume ou nas contas.
