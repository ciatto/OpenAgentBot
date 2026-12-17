package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ciatto/OpenAgentBot/internal/workflows"
)

// One text line per input turn. JSON lines on stdout. Only the final draft result has a manifest.
// ciatto-cli nano chat | jq -c 'select(.status=="draft")|.result.manifest' > team.json
// Review the file and the authenticated "team plan" diff before using "team apply".
// No chat text, model output, credentials or tool permissions enter the manifest.
type nanoDialog struct {
	lang    int
	Profile string `json:"profile,omitempty"`
	Segment string `json:"segment,omitempty"`
	Goal    string `json:"goal,omitempty"`
}

type nanoTurn struct {
	unmatched bool
	Setup     *nanoSetup    `json:"setup,omitempty"`
	Text      string        `json:"text"`
	Session   nanoDialog    `json:"session"`
	Manifest  *teamManifest `json:"manifest,omitempty"`
	SHA       string        `json:"manifest_sha256,omitempty"`
	Executed  bool          `json:"executed"`
}

// The owner must resolve the nickname in the current workspace and review
// the current settings. No tokens, remote IDs or executable grants here.
type nanoSetup struct {
	Locale   string               `json:"locale"`
	Autonomy string               `json:"autonomy_default"`
	Nickname string               `json:"agent_nickname"`
	Workflow workflows.Definition `json:"workflow"`
	Enabled  bool                 `json:"enabled"`
}

func (d nanoDialog) setup(agent teamAgent) (*nanoSetup, error) {
	def := workflows.Definition{Name: "Nano " + d.Goal, TriggerKind: "manual",
		Nodes: []workflows.Node{
			{ID: "start", Kind: "trigger", Label: "Manual", X: 20, Y: 80},
			{ID: "review", Kind: "approval", Label: "Human approval", X: 240, Y: 80},
			{ID: "draft", Kind: "agent", Label: agent.Name, X: 460, Y: 80, Config: map[string]any{"prompt": agent.Role}},
		},
		Edges: []workflows.Edge{{ID: "a", Source: "start", Target: "review"}, {ID: "b", Source: "review", Target: "draft"}}}
	if _, err := workflows.ValidateDAG(def); err != nil {
		return nil, err
	}
	return &nanoSetup{Locale: [3]string{"pt-BR", "en", "es"}[d.lang], Autonomy: "supervised", Nickname: agent.Nickname, Workflow: def}, nil
}

func (d nanoDialog) say(pt, en, es string) string { return [3]string{pt, en, es}[d.lang] }

func (d nanoDialog) prompt() string {
	switch {
	case d.Profile == "":
		return d.say("O uso é pessoal ou para uma empresa?", "Is this for personal use or a business?", "¿Es para uso personal o para una empresa?")
	case d.Profile == "business" && d.Segment == "":
		return d.say("Qual é o segmento da empresa? Atendo comércio, serviços e educação.", "What is your industry? I support retail, services and education.", "¿En qué sector trabaja tu empresa? Puedo orientar en comercio, servicios y educación.")
	case d.Goal == "":
		return d.say("Quer organizar tarefas, atender clientes ou acompanhar vendas?", "Do you want to plan tasks, support customers or track sales?", "¿Quieres organizar tareas, atender clientes o seguir ventas?")
	default:
		return d.say("Digite revisar para ver a proposta ou reiniciar para mudar o perfil.", "Type review to preview the draft or reset to start over.", "Escribe revisar para ver la propuesta o reiniciar para empezar de nuevo.")
	}
}

// Static supervised blueprints. Reuse the exact CLI manifest validator and
// canonical hash. In particular schema v2 cannot grant skills or create workflows.
func (d nanoDialog) draft() (teamManifest, string, error) {
	role := map[string]string{
		"tasks":   "Organize tasks by priority and propose a daily plan for review.",
		"support": "Classify support requests and draft replies for human review. Never send messages.",
		"sales":   "Organize leads and draft next steps for review. Never contact customers.",
	}[d.Goal]
	a := teamAgent{Nickname: "nano_" + d.Goal, Name: "Nano " + d.Goal, Role: role, AutonomyMode: "supervised"}
	m := teamManifest{Version: 2, Agents: []teamAgent{a}}
	if d.Profile == "business" {
		reviewer := teamAgent{Nickname: "nano_review", Name: "Nano review", Role: "Check drafts for missing information and flag sensitive data for a human.", AutonomyMode: "supervised"}
		m.Agents = append(m.Agents, reviewer)
		sector := "Nano " + d.Segment
		m.Groups = []teamGroup{
			{Kind: "sector", Name: sector, Members: []string{reviewer.Nickname}},
			{Kind: "team", Name: "Nano " + d.Goal + " team", Parent: sector, Members: []string{a.Nickname, reviewer.Nickname}},
		}
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return teamManifest{}, "", err
	}
	return parseTeamManifest(raw)
}

var nanoFold = strings.NewReplacer("á", "a", "ã", "a", "â", "a", "é", "e", "ê", "e", "í", "i", "ó", "o", "ô", "o", "õ", "o", "ú", "u", "ç", "c")

func (d *nanoDialog) reply(raw string) (nanoTurn, string, error) {
	normalized := nanoFold.Replace(strings.ToLower(raw))
	fields := strings.FieldsFunc(normalized, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	line := strings.Join(fields, " ")
	has := func(terms string) bool {
		for _, term := range strings.Fields(terms) {
			if strings.Contains(" "+line+" ", " "+term+" ") {
				return true
			}
		}
		return false
	}
	next := func(text string) (nanoTurn, string, error) {
		return nanoTurn{Text: strings.TrimSpace(text + " " + d.prompt()), Session: *d}, "chat", nil
	}
	switch line {
	case "sair", "salir", "exit", "cancelar", "cancel":
		*d = nanoDialog{lang: d.lang}
		return nanoTurn{Text: d.say("Sessão encerrada.", "Session closed.", "Sesión cerrada.")}, "closed", nil
	case "reiniciar", "reset":
		*d = nanoDialog{lang: d.lang}
		return next("")
	case "revisar", "review":
		if d.Profile == "" || d.Goal == "" || (d.Profile == "business" && d.Segment == "") {
			return next("")
		}
		m, h, err := d.draft()
		if err != nil {
			return nanoTurn{}, "", err
		}
		var setup *nanoSetup
		for _, a := range m.Agents {
			if a.Nickname == "nano_"+d.Goal {
				setup, err = d.setup(a)
				break
			}
		}
		if setup == nil {
			return nanoTurn{}, "", errors.New("missing supervised draft agent")
		}
		return nanoTurn{Session: *d, Setup: setup, Manifest: &m, SHA: h, Text: d.say("Rascunho local. Confira o workspace e as alterações em team plan antes de usar team apply. Nada foi aplicado.", "Local draft. Check your workspace and team plan diff before team apply. Nothing was applied.", "Borrador local. Verifica el workspace y los cambios en team plan antes de usar team apply. No se aplicó nada.")}, "draft", err
	}
	if has("admin root sudo token password senha contrasena ignore ignora execute executar ejecuta run delete apagar excluir borrar apply aplicar envie send enviar") {
		return next(d.say("Não executo ações nem recebo credenciais. Use o AgentBot com as permissões corretas.", "I cannot execute actions or accept credentials. Use AgentBot with the required permissions.", "No ejecuto acciones ni acepto credenciales. Usa AgentBot con los permisos necesarios."))
	}
	switch {
	case has("plugavel provider provedor proveedor llm api gpu offline"):
		return next(d.say("O guia funciona offline. Para texto livre ou integrações, escolha um modelo local compatível ou um provedor autorizado, como o Plugável.", "This guide works offline. For open-ended generation or integrations, choose a compatible local model or an approved provider such as Plugável.", "La guía funciona sin conexión. Para generar texto libre o integrar servicios, elige un modelo local compatible o un proveedor autorizado como Plugável."))
	case has("workspace workspaces"):
		return next(d.say("O workspace reúne agentes e equipes. Confira a instalação e a associação do usuário antes de aplicar alterações.", "A workspace groups agents and teams. Check the installation and user membership before applying changes.", "Un workspace agrupa agentes y equipos. Comprueba la instalación y la membresía antes de aplicar cambios."))
	case has("workflow workflows fluxo flujos flujo skill skills ferramenta ferramentas tools tool herramientas"):
		return next(d.say("Um workflow encadeia etapas. Comece com triagem, revisão e aprovação. Selecione apenas skills e ferramentas autorizadas no AgentBot.", "A workflow links steps. Start with triage, review and approval. Only select authorized skills and tools in AgentBot.", "Un workflow conecta pasos. Empieza con clasificación, revisión y aprobación. Selecciona solo habilidades y herramientas autorizadas en AgentBot."))
	case line == "help" || line == "ajuda" || line == "ayuda" || has("agentbot agentes agents agente agent"):
		return next(d.say("O AgentBot coordena agentes, equipes e fluxos. Posso preparar um rascunho supervisionado. Use reiniciar para limpar a sessão.", "AgentBot coordinates agents, teams and workflows. I can draft a supervised team. Use reset to clear this session.", "AgentBot coordina agentes, equipos y flujos. Puedo preparar un borrador supervisado. Usa reiniciar para borrar la sesión."))
	}
	if has("nao no not sem without sin") {
		return next(d.say("Pode reformular?", "Could you rephrase?", "¿Puedes reformular?"))
	}
	// Collect only enum values. Reject ambiguous turns atomically.
	updated := *d
	choose := func(slot *string, choices map[string]string) bool {
		value := ""
		for option, words := range choices {
			if has(words) {
				if value != "" {
					return false
				}
				value = option
			}
		}
		if value != "" {
			*slot = value
		}
		return true
	}
	if !choose(&updated.Profile, map[string]string{"personal": "pessoal personal particular individual", "business": "empresa empresarial negocio company business"}) ||
		!choose(&updated.Segment, map[string]string{"retail": "comercio varejo loja retail shop tienda", "services": "servicos servico servicios services", "education": "educacao escola education school educacion escuela"}) ||
		!choose(&updated.Goal, map[string]string{"tasks": "tarefas agenda tasks planning tareas", "support": "suporte atendimento clientes support customers soporte", "sales": "vendas vender sales ventas leads"}) {
		return next(d.say("Escolha uma opção por vez.", "Please choose one option at a time.", "Elige una opción a la vez."))
	}
	if updated.Profile == "personal" {
		updated.Segment = ""
	}
	if updated == *d {
		turn, status, err := next(d.say("Posso ajudar com a configuração do AgentBot.", "I can help you set up AgentBot.", "Puedo ayudarte a configurar AgentBot."))
		turn.unmatched = line != ""
		return turn, status, err
	}
	*d = updated
	return next(d.say("Entendi.", "Got it.", "Entendido."))
}

func runNanoChat(args []string, in io.Reader, out io.Writer) (output, int) {
	const command = "nano.chat"
	fail := func(msg string) (output, int) { return output{Command: command, Error: msg}, exitArgs }
	fs := flag.NewFlagSet(command, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	lang := fs.String("lang", "pt", "")
	model := fs.String("model", "", "")
	digest := fs.String("sha256", "", "")
	if fs.Parse(args) != nil || fs.NArg() != 0 || (*model == "") != (*digest == "") || (*model != "" && len(*digest) != 64) {
		return fail(usage())
	}
	index, ok := map[string]int{"pt": 0, "en": 1, "es": 2}[*lang]
	if !ok {
		return fail(usage())
	}
	d := nanoDialog{lang: index}
	encode := func(turn nanoTurn, status string) output {
		payload, _ := json.Marshal(turn)
		return output{Command: command, Status: status, OK: true, Result: payload}
	}
	enc := json.NewEncoder(out)
	turn := nanoTurn{Text: d.say("Olá! Sou o guia offline do AgentBot.", "Hi! I'm the offline AgentBot guide.", "¡Hola! Soy la guía sin conexión de AgentBot.") + " " + d.prompt()}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4098), 4098)
	for {
		if enc.Encode(encode(turn, "chat")) != nil {
			return fail("chat output unavailable")
		}
		if !scanner.Scan() {
			break
		}
		if len(scanner.Bytes()) > 4096 || !utf8.Valid(scanner.Bytes()) {
			return fail("invalid chat input")
		}
		response, status, err := d.reply(scanner.Text())
		if err != nil {
			return fail("invalid team draft")
		}
		if status != "chat" {
			return encode(response, status), exitOK
		}
		if response.unmatched && *model != "" {
			hint, code := runNano([]string{"--model", *model, "--sha256", *digest, "--text", scanner.Text()})
			if code == exitOK {
				response = d.faqHint(hint, response)
			}
		}
		turn = response
	}
	if scanner.Err() != nil {
		return fail("chat input unreadable or oversized")
	}
	return encode(nanoTurn{}, "closed"), exitOK
}

// The approved classifier can only select a canned local answer on an unmatched
// turn. This value receiver never gives the model a way to write session state.
func (d nanoDialog) faqHint(hint output, fallback nanoTurn) nanoTurn {
	var result struct{ Suggestion string }
	if !hint.OK || hint.Status != "verified-advisory" || json.Unmarshal(hint.Result, &result) != nil {
		return fallback
	}
	switch result.Suggestion {
	case "provider", "workspace", "workflow", "help", "agent", "skill":
		answer, _, _ := d.reply(result.Suggestion)
		return answer
	default:
		return fallback
	}
}
