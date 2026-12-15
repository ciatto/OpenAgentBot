package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	canonicalCiattoOpsHost        = "ops.ciatto.app"
	capabilityResolverSearchTool  = "ops.capability_search"
	capabilityResolverRecipeTool  = "ops.recipe_plan"
	capabilityResolverMaxTools    = 12
	capabilityResolverMinTopScore = 24
)

type capabilitySearchPayload struct {
	PackVersion string `json:"pack_version"`
	Items       []struct {
		ID            string `json:"id"`
		Kind          string `json:"kind"`
		PreferredTool string `json:"preferred_tool"`
		Score         int    `json:"score"`
	} `json:"items"`
}

type capabilityRecipePayload struct {
	Recipe struct {
		ID    string `json:"id"`
		Steps []struct {
			Tool string `json:"tool"`
		} `json:"steps"`
	} `json:"recipe"`
}

func canonicalCiattoOpsEndpoint(endpoint string) bool {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), canonicalCiattoOpsHost) || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	return strings.TrimRight(u.EscapedPath(), "/") == "/mcp"
}

func (a *application) canonicalCiattoOpsPluginID(ctx context.Context, workspace string) (string, bool) {
	plugins, err := a.plugins(ctx, workspace)
	if err != nil {
		return "", false
	}
	for _, plugin := range plugins {
		if plugin.Enabled && canonicalCiattoOpsEndpoint(plugin.Endpoint) {
			return plugin.ID, true
		}
	}
	return "", false
}

// callCanonicalOpsDiscovery intentionally bypasses per-bot grants only for the
// fixed read-only discovery protocol on the canonical Ciatto Ops endpoint.
// It can reveal semantic capability metadata, but it cannot execute an
// operational provider tool or expand the bot's stored grants.
func (a *application) callCanonicalOpsDiscovery(ctx context.Context, workspace, pluginID, tool string, args json.RawMessage) (json.RawMessage, error) {
	return a.callCanonicalOpsDiscoveryWithClient(ctx, workspace, pluginID, tool, args, safeHTTP())
}

func (a *application) callCanonicalOpsDiscoveryWithClient(ctx context.Context, workspace, pluginID, tool string, args json.RawMessage, httpClient *http.Client) (json.RawMessage, error) {
	switch tool {
	case capabilityResolverSearchTool, capabilityResolverRecipeTool:
	default:
		return nil, errInvalid
	}
	var endpoint, authType string
	var sealed []byte
	if err := a.db.pool.QueryRow(ctx,
		"SELECT endpoint,auth_type,credential FROM bot_plugins WHERE workspace_id=$1 AND id=$2 AND enabled=true",
		workspace, pluginID,
	).Scan(&endpoint, &authType, &sealed); err != nil {
		return nil, errInvalid
	}
	if !canonicalCiattoOpsEndpoint(endpoint) {
		return nil, errInvalid
	}
	token, currentSealed, err := a.pluginBearerToken(ctx, workspace, pluginID, authType, sealed)
	if err != nil {
		return nil, err
	}
	if len(args) == 0 {
		args = json.RawMessage(`{}`)
	}
	if !json.Valid(args) || len(args) > 8192 {
		return nil, errInvalid
	}
	client := &mcpClient{endpoint: endpoint, token: token, http: httpClient}
	if err = client.initialize(ctx); err != nil {
		return nil, err
	}
	var stillEnabled bool
	if err = a.db.pool.QueryRow(ctx,
		"SELECT enabled AND credential=$3 FROM bot_plugins WHERE workspace_id=$1 AND id=$2",
		workspace, pluginID, currentSealed,
	).Scan(&stillEnabled); err != nil || !stillEnabled {
		return nil, errInvalid
	}
	result, err := client.request(ctx, "tools/call", map[string]any{"name": tool, "arguments": args}, false)
	if len(result) > 32000 {
		return nil, errInvalid
	}
	return result, err
}

func toolViewByName(tools []pluginToolView, pluginID, tool string) (pluginToolView, bool) {
	for _, candidate := range tools {
		if candidate.PluginID == pluginID && candidate.Tool == tool {
			return candidate, true
		}
	}
	return pluginToolView{}, false
}

func appendResolvedToolName(names []string, seen map[string]bool, raw string) []string {
	for _, name := range strings.Split(raw, "|") {
		name = strings.TrimSpace(name)
		if !safeMCPIdentifier(name, 128) || seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	return names
}

func parseCapabilitySearchEvidence(evidence pluginCallEvidence) (capabilitySearchPayload, bool) {
	var payload capabilitySearchPayload
	if evidence.IsError || len(evidence.Structured) == 0 || json.Unmarshal(evidence.Structured, &payload) != nil || len(payload.Items) == 0 {
		return payload, false
	}
	if payload.Items[0].Score < capabilityResolverMinTopScore {
		return payload, false
	}
	if len(payload.Items) > 12 {
		payload.Items = payload.Items[:12]
	}
	return payload, true
}

func parseCapabilityRecipeEvidence(evidence pluginCallEvidence) (capabilityRecipePayload, bool) {
	var payload capabilityRecipePayload
	if evidence.IsError || len(evidence.Structured) == 0 || json.Unmarshal(evidence.Structured, &payload) != nil {
		return payload, false
	}
	if !strings.HasPrefix(payload.Recipe.ID, "recipe.") || !safeMCPIdentifier(payload.Recipe.ID, 128) || len(payload.Recipe.Steps) == 0 || len(payload.Recipe.Steps) > 16 {
		return payload, false
	}
	return payload, true
}

// resolveCiattoOpsCapabilityTools performs deterministic discovery before the
// generative planner. It is deliberately restricted to the canonical Ciatto
// Ops endpoint and can only return tools that were already granted to this bot.
// Failure is fail-soft: callers keep the existing local relevance selector.
func (a *application) resolveCiattoOpsCapabilityTools(ctx context.Context, workspace, botID, objective string, all []pluginToolView) ([]pluginToolView, string, bool) {
	return a.resolveCiattoOpsCapabilityToolsWithClient(ctx, workspace, botID, objective, all, safeHTTP())
}

func (a *application) resolveCiattoOpsCapabilityToolsWithClient(ctx context.Context, workspace, botID, objective string, all []pluginToolView, httpClient *http.Client) ([]pluginToolView, string, bool) {
	pluginID, found := a.canonicalCiattoOpsPluginID(ctx, workspace)
	if !found {
		return nil, "", false
	}

	// Discovery is a bounded hint, not the execution objective or authority.
	// Long delegation briefs must not overflow the metadata request contract.
	args, _ := json.Marshal(map[string]any{"query": truncateUTF8Prefix(objective, 4096), "limit": 6})
	raw, err := a.callCanonicalOpsDiscoveryWithClient(ctx, workspace, pluginID, capabilityResolverSearchTool, args, httpClient)
	if err != nil {
		return nil, "", false
	}
	evidence, err := normalizePluginCallResult(raw)
	if err != nil {
		return nil, "", false
	}
	search, ok := parseCapabilitySearchEvidence(evidence)
	if !ok {
		return nil, "", false
	}

	names := make([]string, 0, capabilityResolverMaxTools)
	seenNames := map[string]bool{}
	recipeIDs := make([]string, 0, 2)
	for _, item := range search.Items {
		if item.PreferredTool != "" {
			names = appendResolvedToolName(names, seenNames, item.PreferredTool)
		}
		if item.Kind == "recipe" && strings.HasPrefix(item.ID, "recipe.") && safeMCPIdentifier(item.ID, 128) && len(recipeIDs) < 2 {
			recipeIDs = append(recipeIDs, item.ID)
		}
		if len(names) >= capabilityResolverMaxTools {
			break
		}
	}

	for _, recipeID := range recipeIDs {
		recipeArgs, _ := json.Marshal(map[string]string{"id": recipeID})
		recipeRaw, recipeErr := a.callCanonicalOpsDiscoveryWithClient(ctx, workspace, pluginID, capabilityResolverRecipeTool, recipeArgs, httpClient)
		if recipeErr != nil {
			continue
		}
		recipeEvidence, recipeErr := normalizePluginCallResult(recipeRaw)
		if recipeErr != nil {
			continue
		}
		recipe, valid := parseCapabilityRecipeEvidence(recipeEvidence)
		if !valid || recipe.Recipe.ID != recipeID {
			continue
		}
		for _, step := range recipe.Recipe.Steps {
			names = appendResolvedToolName(names, seenNames, step.Tool)
			if len(names) >= capabilityResolverMaxTools {
				break
			}
		}
		if len(names) >= capabilityResolverMaxTools {
			break
		}
	}

	resolved := make([]pluginToolView, 0, len(names))
	for _, name := range names {
		if tool, granted := toolViewByName(all, pluginID, name); granted {
			resolved = append(resolved, tool)
			if len(resolved) >= capabilityResolverMaxTools {
				break
			}
		}
	}
	// Core-profile connections advertise routers rather than every provider
	// operation. Preserve discovered names as bounded DATA, never as granted
	// tools, and retain only routers already present in this executor's catalog.
	discovery := opsDiscoveryEvidence(pluginID, search.PackVersion, names)
	for _, route := range []string{"ops.capability_search", "ops.describe_tool", "ops.invoke_read", "ops.invoke"} {
		if candidate, granted := toolViewByName(all, pluginID, route); granted {
			if _, exists := toolViewByName(resolved, pluginID, route); !exists {
				resolved = append(resolved, candidate)
			}
		}
	}
	if len(resolved) == 0 {
		return nil, discovery, false
	}

	// Preserve a small number of relevant controls from other plugins without
	// re-expanding the Ciatto Ops schema catalog.
	for _, extra := range selectRelevantToolViews(all, objective, capabilityResolverMaxTools) {
		if extra.PluginID == pluginID {
			continue
		}
		key := extra.PluginID + "\x00" + extra.Tool
		duplicate := false
		for _, current := range resolved {
			if current.PluginID+"\x00"+current.Tool == key {
				duplicate = true
				break
			}
		}
		if !duplicate {
			resolved = append(resolved, extra)
		}
		if len(resolved) >= capabilityResolverMaxTools {
			break
		}
	}
	return resolved, discovery, true
}

func opsDiscoveryEvidence(pluginID, pack string, names []string) string {
	if !safeMCPIdentifier(pluginID, 128) {
		return ""
	}
	selected := []string{}
	seen := map[string]bool{}
	for _, name := range names {
		if safeMCPIdentifier(name, 128) && !seen[name] && len(selected) < capabilityResolverMaxTools {
			selected = append(selected, name)
			seen[name] = true
		}
	}
	if len(selected) == 0 {
		return ""
	}
	if !safeMCPIdentifier(pack, 64) {
		pack = ""
	}
	raw, _ := json.Marshal(map[string]any{
		"source": "canonical_ops_capability_search", "plugin_id": pluginID,
		"observed_at": time.Now().UTC().Format(time.RFC3339), "pack_version": pack,
		"preferred_tools": selected, "execution_authority": false, "permissions_changed": false,
	})
	return untrustedPluginDataBlock("", raw)
}
