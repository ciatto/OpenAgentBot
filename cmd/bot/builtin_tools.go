package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Native tools (1.11.0). Every bot gets research, page reading, sandboxed
// Python and image generation without connecting a plugin. They run through
// the same plugin pipeline (planner catalog, receipts, idempotency, failure
// budget) under the reserved plugin id below, and none of them mutates an
// external system, so they are read-only for the approval policy.
const builtinPluginID = "ciatto"

var errBuiltinUnavailable = errors.New("native tool unavailable")

func builtinToolViews() []pluginToolView {
	schema := func(raw string) json.RawMessage { return json.RawMessage(raw) }
	return []pluginToolView{
		{
			PluginID: builtinPluginID, PluginName: "Ciatto (nativo)", Tool: "web_search", ReadOnly: true,
			Description: "Pesquisa a web em tempo real e devolve resposta resumida com citações (título e URL) e as consultas executadas. Use para fatos atuais, notícias, preços, versões, documentação e qualquer informação que possa ter mudado. Faça consultas específicas e repita com outra formulação quando necessário.",
			InputSchema: schema(`{"type":"object","properties":{"query":{"type":"string","minLength":2,"maxLength":800},"depth":{"type":"string","enum":["low","medium","high"]}},"required":["query"],"additionalProperties":false}`),
		},
		{
			PluginID: builtinPluginID, PluginName: "Ciatto (nativo)", Tool: "web_fetch", ReadOnly: true,
			Description: "Lê uma página pública (http/https) e devolve título, URL final e texto principal. Use para abrir uma fonte citada, documentação ou artigo e verificar o conteúdo original. Não acessa redes privadas nem páginas que exigem login.",
			InputSchema: schema(`{"type":"object","properties":{"url":{"type":"string","minLength":8,"maxLength":2048},"max_chars":{"type":"integer","minimum":500,"maximum":40000}},"required":["url"],"additionalProperties":false}`),
		},
		{
			PluginID: builtinPluginID, PluginName: "Ciatto (nativo)", Tool: "run_python", ReadOnly: true,
			Description: "Executa código Python 3.12 (biblioteca padrão: math, statistics, json, csv, re, datetime, decimal, fractions, itertools, collections, random, hashlib, textwrap, difflib) em sandbox isolado, sem rede e sem arquivos, com limite de 20 s e 256 MB. Use para cálculos exatos, análise de dados enviados no próprio código, conversões, simulações e validação de raciocínio. Imprima o resultado com print().",
			InputSchema: schema(`{"type":"object","properties":{"code":{"type":"string","minLength":1,"maxLength":60000}},"required":["code"],"additionalProperties":false}`),
		},
		{
			PluginID: builtinPluginID, PluginName: "Ciatto (nativo)", Tool: "generate_image", ReadOnly: true,
			Description: "Gera uma imagem a partir de uma descrição detalhada (estilo, composição, cores, texto desejado). Devolve um markdown de imagem pronto para incluir na resposta final exatamente como recebido.",
			InputSchema: schema(`{"type":"object","properties":{"prompt":{"type":"string","minLength":3,"maxLength":4000},"size":{"type":"string","enum":["1024x1024","1536x1024","1024x1536"]}},"required":["prompt"],"additionalProperties":false}`),
		},
	}
}

func builtinToolGuidance() string {
	return "\nFERRAMENTAS NATIVAS (plugin_id \"ciatto\", sempre disponíveis): web_search para informação atual com fontes; web_fetch para ler a fonte original; run_python para cálculo exato e análise de dados; generate_image para criar imagens. " +
		"Prefira evidência obtida por essas ferramentas a conhecimento de memória quando o pedido depender de fatos atuais, números ou cálculos. Cite as URLs usadas na resposta final. " +
		"Quando generate_image devolver markdown de imagem, inclua-o literalmente na resposta final."
}

func isBuiltinTool(tool string) bool {
	for _, view := range builtinToolViews() {
		if view.Tool == tool {
			return true
		}
	}
	return false
}

func mcpTextResult(text string, structured any, isError bool) (json.RawMessage, error) {
	out := map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": isError}
	if structured != nil {
		out["structuredContent"] = structured
	}
	return json.Marshal(out)
}

func (a *application) callBuiltin(ctx context.Context, ws, tool string, args json.RawMessage) (json.RawMessage, error) {
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if !json.Valid(args) || len(args) > 64000 {
		return nil, errInvalid
	}
	for _, view := range builtinToolViews() {
		if view.Tool == tool {
			if err := validatePluginArguments(view.InputSchema, args); err != nil {
				return nil, err
			}
		}
	}
	switch tool {
	case "web_search":
		var in struct {
			Query string `json:"query"`
			Depth string `json:"depth"`
		}
		if json.Unmarshal(args, &in) != nil {
			return nil, errInvalid
		}
		out, err := a.webSearch(ctx, in.Query, in.Depth)
		if err != nil {
			return mcpTextResult("Pesquisa indisponível: "+userSafeToolError(err), nil, true)
		}
		var b strings.Builder
		b.WriteString(out.Answer)
		if len(out.Citations) > 0 {
			b.WriteString("\n\nFontes:\n")
			for i, c := range out.Citations {
				fmt.Fprintf(&b, "%d. %s — %s\n", i+1, strings.TrimSpace(c.Title), c.URL)
			}
		}
		return mcpTextResult(b.String(), out, false)
	case "web_fetch":
		var in struct {
			URL      string `json:"url"`
			MaxChars int    `json:"max_chars"`
		}
		if json.Unmarshal(args, &in) != nil {
			return nil, errInvalid
		}
		page, err := fetchPublicPage(ctx, in.URL, in.MaxChars)
		if err != nil {
			return mcpTextResult("Não foi possível ler a página: "+userSafeToolError(err), nil, true)
		}
		text := fmt.Sprintf("Título: %s\nURL final: %s\nTipo: %s\n\n%s", page.Title, page.URL, page.ContentType, page.Text)
		if page.Truncated {
			text += "\n\n[conteúdo truncado]"
		}
		return mcpTextResult(text, map[string]any{"url": page.URL, "title": page.Title, "content_type": page.ContentType, "truncated": page.Truncated, "chars": len([]rune(page.Text))}, false)
	case "run_python":
		var in struct {
			Code string `json:"code"`
		}
		if json.Unmarshal(args, &in) != nil {
			return nil, errInvalid
		}
		result, err := runPythonSandbox(ctx, in.Code)
		if err != nil {
			return mcpTextResult("Sandbox Python indisponível: "+userSafeToolError(err), nil, true)
		}
		text := "stdout:\n" + result.Stdout
		if result.Stderr != "" {
			text += "\nstderr:\n" + result.Stderr
		}
		text += fmt.Sprintf("\nexit_code: %d · duração: %d ms", result.ExitCode, result.DurationMS)
		if result.TimedOut {
			text += " · interrompido por limite de tempo"
		}
		return mcpTextResult(text, result, result.ExitCode != 0 || result.TimedOut)
	case "generate_image":
		var in struct {
			Prompt string `json:"prompt"`
			Size   string `json:"size"`
		}
		if json.Unmarshal(args, &in) != nil {
			return nil, errInvalid
		}
		image, err := a.generateImage(ctx, ws, in.Prompt, in.Size)
		if err != nil {
			return mcpTextResult("Geração de imagem indisponível: "+userSafeToolError(err), nil, true)
		}
		alt := truncateUTF8Prefix(strings.Join(strings.Fields(strings.NewReplacer("[", "", "]", "", "(", "", ")", "").Replace(in.Prompt)), " "), 120)
		markdown := fmt.Sprintf("![%s](%s)", alt, image.URL)
		return mcpTextResult("Imagem gerada. Inclua literalmente na resposta final:\n"+markdown, map[string]any{"markdown": markdown, "asset_id": image.AssetID, "mime_type": image.MIMEType}, false)
	default:
		return nil, errors.New("native tool not found")
	}
}

// Error text shown to the model and user never carries URLs with tokens,
// provider bodies or internal addresses.
func userSafeToolError(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "tempo limite excedido"
	case errors.Is(err, errAICredentialsUnavailable):
		return "credencial de IA indisponível"
	case errors.Is(err, errPrivateDestination):
		return "destino privado ou não permitido"
	case errors.Is(err, errUnsupportedContent):
		return "tipo de conteúdo não suportado"
	case errors.Is(err, errBuiltinUnavailable):
		return "capacidade indisponível no momento"
	}
	var gw gatewayError
	if errors.As(err, &gw) {
		if gw.Code != "" {
			return "Ciatto AI " + gw.Code
		}
		return fmt.Sprintf("Ciatto AI status %d", gw.Status)
	}
	return "falha temporária"
}

type gatewayError struct {
	Status int
	Code   string
}

func (e gatewayError) Error() string { return fmt.Sprintf("gateway %d %s", e.Status, e.Code) }

var gatewayErrorCode = regexp.MustCompile(`^[A-Z0-9_]{2,64}$`)

func (a *application) gatewayCapability(ctx context.Context, payload map[string]any, key string) (json.RawMessage, error) {
	token, err := a.aiBearer(ctx)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(a.cfg.gatewayURL, "/")+"/v1/capabilities/execute", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	resp, err := newAIGatewayClient(150 * time.Second).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, err
	}
	var wire struct {
		Data  json.RawMessage `json:"data"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &wire)
	if resp.StatusCode != http.StatusOK || len(wire.Data) == 0 {
		code := wire.Error.Code
		if !gatewayErrorCode.MatchString(code) {
			code = ""
		}
		return nil, gatewayError{Status: resp.StatusCode, Code: code}
	}
	return wire.Data, nil
}

type webSearchCitation struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type webSearchResult struct {
	Answer    string              `json:"answer"`
	Citations []webSearchCitation `json:"citations"`
	Queries   []string            `json:"queries,omitempty"`
}

func (a *application) webSearch(ctx context.Context, query, depth string) (webSearchResult, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return webSearchResult{}, errInvalid
	}
	params := map[string]any{"max_output_tokens": 1600}
	switch depth {
	case "low", "medium", "high":
		params["search_context_size"] = depth
	}
	data, err := a.gatewayCapability(ctx, map[string]any{
		"capability": "web.search",
		"input":      map[string]any{"query": query},
		"parameters": params,
		"metadata":   map[string]string{"surface": "ciatto-bot", "tool": "web_search"},
	}, "bot-search-"+digest(query + "\x00" + depth + "\x00" + time.Now().UTC().Format("2006-01-02T15:04"))[:40])
	if err != nil {
		return webSearchResult{}, err
	}
	var wire struct {
		Output webSearchResult `json:"output"`
	}
	if json.Unmarshal(data, &wire) != nil || strings.TrimSpace(wire.Output.Answer) == "" {
		return webSearchResult{}, errBuiltinUnavailable
	}
	out := wire.Output
	out.Answer = truncateUTF8Prefix(strings.TrimSpace(out.Answer), 8000)
	clean := out.Citations[:0]
	for _, c := range out.Citations {
		if href, ok := safeCitationURL(c.URL); ok && len(clean) < 12 {
			clean = append(clean, webSearchCitation{Title: truncateUTF8Prefix(strings.TrimSpace(c.Title), 200), URL: href})
		}
	}
	out.Citations = clean
	return out, nil
}

type generatedImage struct {
	AssetID  string
	MIMEType string
	URL      string
}

var assetIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

func (a *application) generateImage(ctx context.Context, ws, prompt, size string) (generatedImage, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return generatedImage{}, errInvalid
	}
	params := map[string]any{}
	if size != "" {
		params["size"] = size
	}
	data, err := a.gatewayCapability(ctx, map[string]any{
		"capability": "image.generate",
		"prompt":     prompt,
		"parameters": params,
		"metadata":   map[string]string{"surface": "ciatto-bot", "tool": "generate_image"},
	}, "bot-image-"+digest(ws + "\x00" + prompt + "\x00" + size + "\x00" + time.Now().UTC().Format("2006-01-02T15:04"))[:40])
	if err != nil {
		return generatedImage{}, err
	}
	var wire struct {
		Assets []struct {
			ID       string `json:"id"`
			MIMEType string `json:"mime_type"`
		} `json:"assets"`
	}
	if json.Unmarshal(data, &wire) != nil || len(wire.Assets) == 0 || !assetIDPattern.MatchString(wire.Assets[0].ID) {
		return generatedImage{}, errBuiltinUnavailable
	}
	asset := wire.Assets[0]
	return generatedImage{AssetID: asset.ID, MIMEType: asset.MIMEType, URL: "/api/assets/" + asset.ID + "?sig=" + a.assetSignature(ws, asset.ID)}, nil
}

// Assets live under the Bot's single Ciatto AI service principal, so the
// workspace boundary is enforced by an HMAC that binds the asset to the
// workspace that generated it. Another workspace cannot present a valid
// signature for the same asset id.
func (a *application) assetSignature(ws, assetID string) string {
	mac := hmac.New(sha256.New, []byte("ciatto-bot-asset-v1\x00"+a.cfg.encryptionKey))
	mac.Write([]byte(ws + "\x00" + assetID))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))[:32]
}

func (a *application) assetHTTP(w http.ResponseWriter, r *http.Request, who actor) {
	id := r.PathValue("id")
	sig := r.URL.Query().Get("sig")
	if !assetIDPattern.MatchString(id) || len(sig) != 32 || !hmac.Equal([]byte(sig), []byte(a.assetSignature(who.workspace, id))) {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Arquivo não encontrado.")
		return
	}
	token, err := a.aiBearer(r.Context())
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "AI_UNAVAILABLE", "Arquivo indisponível no momento.")
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, strings.TrimRight(a.cfg.gatewayURL, "/")+"/v1/assets/"+id, nil)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "AI_UNAVAILABLE", "Arquivo indisponível no momento.")
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := newAIGatewayClient(60 * time.Second).Do(req)
	if err != nil {
		writeError(w, http.StatusBadGateway, "ASSET_UNAVAILABLE", "Arquivo indisponível no momento.")
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "Arquivo não encontrado.")
		return
	}
	contentType := resp.Header.Get("Content-Type")
	if !strings.HasPrefix(contentType, "image/") || strings.Contains(contentType, "svg") {
		writeError(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_ASSET", "Tipo de arquivo não suportado.")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", "inline")
	_, _ = io.Copy(w, io.LimitReader(resp.Body, 32<<20))
}
