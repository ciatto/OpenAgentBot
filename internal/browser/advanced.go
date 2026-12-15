package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type TabInfo struct {
	TargetID     string    `json:"target_id"`
	Title        string    `json:"title"`
	URL          string    `json:"url"`
	Type         string    `json:"type,omitempty"`
	Active       bool      `json:"active"`
	Suspended    bool      `json:"suspended"`
	LastActiveAt time.Time `json:"last_active_at"`
}

type SequenceStep struct {
	Action          string  `json:"action"` // navigate | click | type | key | wait_selector | eval | snapshot
	URL             string  `json:"url,omitempty"`
	Selector        string  `json:"selector,omitempty"`
	WaitForSelector string  `json:"wait_for_selector,omitempty"`
	Text            string  `json:"text,omitempty"`
	Key             string  `json:"key,omitempty"`
	Script          string  `json:"script,omitempty"`
	X               float64 `json:"x,omitempty"`
	Y               float64 `json:"y,omitempty"`
	TimeoutMs       int     `json:"timeout_ms,omitempty"`
	Retries         int     `json:"retries,omitempty"`
	OnError         string  `json:"on_error,omitempty"` // abort | skip | handoff
}

type SequenceResult struct {
	CompletedSteps  int      `json:"completed_steps"`
	HandoffRequired bool     `json:"handoff_required,omitempty"`
	HandoffReason   string   `json:"handoff_reason,omitempty"`
	FailedStep      int      `json:"failed_step,omitempty"`
	Logs            []string `json:"logs"`
}

type RecordedStep struct {
	Action    string  `json:"action"` // navigate | click | type | key
	URL       string  `json:"url,omitempty"`
	Selector  string  `json:"selector,omitempty"`
	Text      string  `json:"text,omitempty"`
	Key       string  `json:"key,omitempty"`
	X         float64 `json:"x,omitempty"`
	Y         float64 `json:"y,omitempty"`
	Timestamp string  `json:"timestamp,omitempty"`
}

type WorkflowDraftNode struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	Label  string         `json:"label"`
	X      float64        `json:"x"`
	Y      float64        `json:"y"`
	Config map[string]any `json:"config,omitempty"`
}

type WorkflowDraftEdge struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	Target    string `json:"target"`
	Condition string `json:"condition"`
}

func ValidateProxyURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if strings.ContainsAny(raw, "\r\n\t ") {
		return "", errors.New("proxy_url inválido")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errors.New("proxy_url inválido")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
		return u.String(), nil
	default:
		return "", errors.New("proxy deve usar http, https ou socks5")
	}
}

func (m *Manager) ListTabs(ctx context.Context, key string) ([]TabInfo, error) {
	var out []TabInfo
	if sess, ok := m.getSession(key); ok && sess.cdp != nil {
		var res struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				URL      string `json:"url"`
				Attached bool   `json:"attached"`
			} `json:"targetInfos"`
		}
		if err := sess.cdp.Call(ctx, "Target.getTargets", map[string]any{}, &res); err == nil {
			for idx, t := range res.TargetInfos {
				if t.Type != "page" {
					continue
				}
				out = append(out, TabInfo{
					TargetID:     t.TargetID,
					Title:        t.Title,
					URL:          t.URL,
					Type:         t.Type,
					Active:       idx == 0 || t.Attached,
					LastActiveAt: time.Now().UTC(),
				})
			}
		}
	}
	m.mu.Lock()
	suspended := append([]TabInfo(nil), m.suspendedTabs[key]...)
	m.mu.Unlock()
	out = append(out, suspended...)
	return out, nil
}

func (m *Manager) NewTab(ctx context.Context, key, rawURL string) (TabInfo, error) {
	clean := "about:blank"
	if strings.TrimSpace(rawURL) != "" {
		v, err := ValidateBrowserURL(rawURL)
		if err != nil {
			return TabInfo{}, err
		}
		clean = v
	}
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return TabInfo{}, err
	}
	var res struct {
		TargetID string `json:"targetId"`
	}
	if err := sess.cdp.Call(ctx, "Target.createTarget", map[string]any{"url": clean}, &res); err != nil {
		return TabInfo{}, err
	}
	return TabInfo{
		TargetID:     res.TargetID,
		URL:          clean,
		Title:        clean,
		Active:       true,
		LastActiveAt: time.Now().UTC(),
	}, nil
}

func (m *Manager) ActivateTab(ctx context.Context, key, targetID string) error {
	m.mu.Lock()
	var restoredURL string
	list := m.suspendedTabs[key]
	kept := make([]TabInfo, 0, len(list))
	for _, t := range list {
		if t.TargetID == targetID {
			restoredURL = t.URL
			continue
		}
		kept = append(kept, t)
	}
	if m.suspendedTabs != nil {
		m.suspendedTabs[key] = kept
	}
	m.mu.Unlock()

	if restoredURL != "" {
		_, err := m.NewTab(ctx, key, restoredURL)
		return err
	}
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	return sess.cdp.Call(ctx, "Target.activateTarget", map[string]any{"targetId": targetID}, nil)
}

func (m *Manager) CloseTab(ctx context.Context, key, targetID string) error {
	m.mu.Lock()
	if m.suspendedTabs != nil {
		list := m.suspendedTabs[key]
		kept := make([]TabInfo, 0, len(list))
		for _, t := range list {
			if t.TargetID != targetID {
				kept = append(kept, t)
			}
		}
		m.suspendedTabs[key] = kept
	}
	m.mu.Unlock()

	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	return sess.cdp.Call(ctx, "Target.closeTarget", map[string]any{"targetId": targetID}, nil)
}

// SuspendIdleTabs freezes non-active background tabs into lightweight suspended entries to free browser RAM.
func (m *Manager) SuspendIdleTabs(ctx context.Context, key string) (int, error) {
	tabs, err := m.ListTabs(ctx, key)
	if err != nil {
		return 0, err
	}
	suspendedCount := 0
	for _, tab := range tabs {
		if tab.Suspended || tab.Active {
			continue
		}
		if err := m.CloseTab(ctx, key, tab.TargetID); err == nil {
			tab.Suspended = true
			tab.Active = false
			m.mu.Lock()
			if m.suspendedTabs == nil {
				m.suspendedTabs = make(map[string][]TabInfo)
			}
			m.suspendedTabs[key] = append(m.suspendedTabs[key], tab)
			m.mu.Unlock()
			suspendedCount++
		}
	}
	return suspendedCount, nil
}

func (m *Manager) HandleDialog(ctx context.Context, key string, accept bool, promptText string) error {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	params := map[string]any{"accept": accept}
	if promptText != "" {
		params["promptText"] = promptText
	}
	return sess.cdp.Call(ctx, "Page.handleJavaScriptDialog", params, nil)
}

func (m *Manager) DetectAuthOrCaptcha(ctx context.Context, key string) (bool, string) {
	sess, ok := m.getSession(key)
	if !ok || sess.cdp == nil {
		return false, ""
	}
	js := `(()=>{const hasPwd=!!document.querySelector('input[type="password"]');const hasCaptcha=!!document.querySelector('iframe[src*="recaptcha"],iframe[src*="hcaptcha"],iframe[src*="turnstile"],[data-sitekey]');return {hasPwd,hasCaptcha};})()`
	raw, err := m.evalJSON(ctx, sess.cdp, js)
	if err != nil {
		return false, ""
	}
	var st struct {
		HasPwd     bool `json:"hasPwd"`
		HasCaptcha bool `json:"hasCaptcha"`
	}
	if json.Unmarshal(raw, &st) == nil {
		if st.HasCaptcha {
			return true, "captcha"
		}
		if st.HasPwd {
			return true, "login"
		}
	}
	return false, ""
}

func (m *Manager) waitForSelector(ctx context.Context, key, selector string, timeoutMs int) error {
	if strings.TrimSpace(selector) == "" {
		return nil
	}
	if timeoutMs <= 0 || timeoutMs > 30000 {
		timeoutMs = 5000
	}
	selJSON, _ := json.Marshal(selector)
	deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
	for time.Now().Before(deadline) {
		raw, err := m.Evaluate(ctx, key, fmt.Sprintf(`!!document.querySelector(%s)`, selJSON))
		if err == nil && strings.TrimSpace(string(raw)) == "true" {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return fmt.Errorf("timeout aguardando seletor %s", selector)
}

func (m *Manager) RunSequence(ctx context.Context, key string, steps []SequenceStep) (SequenceResult, error) {
	var res SequenceResult
	for idx, step := range steps {
		if step.WaitForSelector != "" {
			if err := m.waitForSelector(ctx, key, step.WaitForSelector, step.TimeoutMs); err != nil {
				if step.OnError == "skip" {
					res.Logs = append(res.Logs, fmt.Sprintf("step %d skipped: %v", idx+1, err))
					continue
				}
				if step.OnError == "handoff" {
					res.HandoffRequired = true
					res.HandoffReason = "confirmation"
					res.FailedStep = idx
					res.Logs = append(res.Logs, fmt.Sprintf("step %d handoff requested: %v", idx+1, err))
					return res, nil
				}
				return res, fmt.Errorf("step %d (%s): %w", idx+1, step.Action, err)
			}
		}
		attempts := step.Retries + 1
		if attempts < 1 || attempts > 5 {
			attempts = 1
		}
		var stepErr error
		for a := 0; a < attempts; a++ {
			switch step.Action {
			case "navigate":
				stepErr = m.Navigate(ctx, key, step.URL)
			case "click":
				stepErr = m.Click(ctx, key, step.X, step.Y)
			case "type":
				stepErr = m.Type(ctx, key, step.Text)
			case "key":
				stepErr = m.PressKey(ctx, key, step.Key)
			case "eval":
				_, stepErr = m.Evaluate(ctx, key, step.Script)
			case "snapshot":
				_, stepErr = m.SnapshotDOM(ctx, key)
			case "wait_selector":
				stepErr = m.waitForSelector(ctx, key, step.Selector, step.TimeoutMs)
			default:
				stepErr = fmt.Errorf("ação de sequência desconhecida: %s", step.Action)
			}
			if stepErr == nil {
				break
			}
		}
		if stepErr != nil {
			if step.OnError == "skip" {
				res.Logs = append(res.Logs, fmt.Sprintf("step %d skipped: %v", idx+1, stepErr))
				continue
			}
			if step.OnError == "handoff" {
				res.HandoffRequired = true
				res.HandoffReason = "confirmation"
				res.FailedStep = idx
				return res, nil
			}
			res.FailedStep = idx
			return res, fmt.Errorf("step %d (%s): %w", idx+1, step.Action, stepErr)
		}
		res.CompletedSteps++
		res.Logs = append(res.Logs, fmt.Sprintf("step %d (%s): ok", idx+1, step.Action))
	}
	return res, nil
}

// RecordingToWorkflow converts recorded browser user steps into a runnable DAG workflow definition.
func RecordingToWorkflow(name, botID, startURL string, steps []RecordedStep) ([]WorkflowDraftNode, []WorkflowDraftEdge) {
	nodes := []WorkflowDraftNode{
		{ID: "trigger_rec", Kind: "trigger", Label: "Início Gravado", X: 30, Y: 90, Config: map[string]any{}},
	}
	edges := []WorkflowDraftEdge{}
	prevID := "trigger_rec"

	if strings.TrimSpace(startURL) != "" {
		openID := "browser_open"
		nodes = append(nodes, WorkflowDraftNode{
			ID: openID, Kind: "browser", Label: "Abrir URL Inicial", X: 220, Y: 90,
			Config: map[string]any{"bot_id": botID, "action": "navigate", "url": startURL},
		})
		edges = append(edges, WorkflowDraftEdge{ID: "e_open", Source: prevID, Target: openID, Condition: "always"})
		prevID = openID
	}

	for idx, st := range steps {
		nid := fmt.Sprintf("browser_step_%d", idx+1)
		nodes = append(nodes, WorkflowDraftNode{
			ID:    nid,
			Kind:  "browser",
			Label: fmt.Sprintf("%s #%d", st.Action, idx+1),
			X:     220 + float64(idx+1)*180,
			Y:     90,
			Config: map[string]any{
				"bot_id": botID, "action": st.Action, "url": st.URL,
				"selector": st.Selector, "text": st.Text, "key": st.Key, "x": st.X, "y": st.Y,
			},
		})
		edges = append(edges, WorkflowDraftEdge{
			ID:        fmt.Sprintf("e_rec_%d", idx+1),
			Source:    prevID,
			Target:    nid,
			Condition: "always",
		})
		prevID = nid
	}

	notifyID := "notify_rec"
	nodes = append(nodes, WorkflowDraftNode{
		ID: notifyID, Kind: "notify", Label: "Resumo " + name,
		X: 220 + float64(len(steps)+1)*180, Y: 90,
		Config: map[string]any{"message": fmt.Sprintf("Automação gravada '%s' concluída: {{nodes.%s}}", name, prevID)},
	})
	edges = append(edges, WorkflowDraftEdge{ID: "e_notify", Source: prevID, Target: notifyID, Condition: "always"})
	return nodes, edges
}
