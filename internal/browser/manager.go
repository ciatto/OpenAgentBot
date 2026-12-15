package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var devToolsLineRe = regexp.MustCompile(`DevTools listening on (ws://[^\s]+)`)

type OpenOptions struct {
	URL                string `json:"url"`
	Headed             bool   `json:"headed"`
	ProfileID          string `json:"profile_id,omitempty"`
	ProxyURL           string `json:"proxy_url,omitempty"`
	UserAgent          string `json:"user_agent,omitempty"`
	ExitRunnerID       string `json:"exit_runner_id,omitempty"`
	IdleSuspendSeconds int    `json:"idle_suspend_seconds,omitempty"`
}

type BrowserStatus struct {
	Available  bool   `json:"available"`
	Running    bool   `json:"running"`
	Headed     bool   `json:"headed"`
	BinaryPath string `json:"binary_path,omitempty"`
	URL        string `json:"url,omitempty"`
	Title      string `json:"title,omitempty"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
}

type ScreenshotResult struct {
	DataBase64 string `json:"data_base64"`
	MimeType   string `json:"mime_type"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Headed     bool   `json:"headed"`
}

type DOMElement struct {
	Tag      string `json:"tag"`
	Type     string `json:"type,omitempty"`
	Text     string `json:"text,omitempty"`
	Href     string `json:"href,omitempty"`
	Selector string `json:"selector"`
}

type DOMSnapshot struct {
	URL         string       `json:"url"`
	Title       string       `json:"title"`
	TextPreview string       `json:"text_preview"`
	Elements    []DOMElement `json:"elements"`
}

type browserSession struct {
	cmd       *exec.Cmd
	cdp       *CDPClient
	headed    bool
	debugPort string
	profileID string
	proxyURL  string
	done      chan struct{}
}

// Manager manages per-bot and shared-profile persistent Chromium/Chrome CDP instances.
type Manager struct {
	dataDir       string
	mu            sync.Mutex
	procs         map[string]*browserSession
	suspendedTabs map[string][]TabInfo
}

func NewManager(dataDir string) *Manager {
	if strings.TrimSpace(dataDir) == "" {
		dataDir = os.TempDir()
	}
	return &Manager{
		dataDir:       dataDir,
		procs:         make(map[string]*browserSession),
		suspendedTabs: make(map[string][]TabInfo),
	}
}

// InjectTestClient attaches an already-dialed CDPClient under key for unit tests.
func (m *Manager) InjectTestClient(key string, client *CDPClient) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.procs[key] = &browserSession{cdp: client, headed: false, done: make(chan struct{})}
	close(m.procs[key].done)
}

func FindChromeBinary() string {
	if env := strings.TrimSpace(os.Getenv("CIATTO_BROWSER_BIN")); env != "" {
		if _, err := os.Stat(env); err == nil {
			return env
		}
	}
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
		}
	case "windows":
		candidates = []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`,
		}
	default:
		candidates = []string{
			"/usr/bin/google-chrome",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, bin := range []string{"google-chrome", "chromium", "chromium-browser", "chrome", "msedge"} {
		if found, err := exec.LookPath(bin); err == nil {
			return found
		}
	}
	return ""
}

func ValidateBrowserURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("only http and https URLs are permitted")
	}
	if u.Host == "" {
		return "", errors.New("missing URL host")
	}
	return u.String(), nil
}

func sanitizeKey(key string) string {
	var b strings.Builder
	for _, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "default"
	}
	return b.String()
}

func (m *Manager) getSession(key string) (*browserSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	sess, ok := m.procs[key]
	if !ok || sess == nil || sess.cdp == nil {
		return nil, false
	}
	return sess, true
}

func (m *Manager) Open(ctx context.Context, key string, opts OpenOptions) (BrowserStatus, error) {
	navURL, err := ValidateBrowserURL(opts.URL)
	if err != nil {
		return BrowserStatus{}, err
	}
	proxyURL, err := ValidateProxyURL(opts.ProxyURL)
	if err != nil {
		return BrowserStatus{}, err
	}

	m.mu.Lock()
	existing := m.procs[key]
	m.mu.Unlock()

	if existing != nil && existing.cdp != nil && existing.headed == opts.Headed && existing.profileID == opts.ProfileID && existing.proxyURL == proxyURL {
		if navURL != "" {
			if err := m.Navigate(ctx, key, navURL); err != nil {
				return BrowserStatus{}, err
			}
		}
		return m.Status(ctx, key), nil
	}
	if existing != nil {
		_ = m.Close(ctx, key)
	}

	bin := FindChromeBinary()
	if bin == "" {
		return BrowserStatus{Available: false}, errors.New("nenhum navegador Chrome/Chromium encontrado no sistema (defina CIATTO_BROWSER_BIN)")
	}

	profileKey := key
	if strings.TrimSpace(opts.ProfileID) != "" {
		profileKey = "profile_" + opts.ProfileID
	}
	profileDir := filepath.Join(m.dataDir, "browser-profiles", sanitizeKey(profileKey))
	if err := os.MkdirAll(profileDir, 0755); err != nil {
		return BrowserStatus{}, err
	}

	args := []string{
		"--remote-debugging-port=0",
		"--remote-allow-origins=*",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-dev-shm-usage",
		"--window-size=1280,800",
	}
	if proxyURL != "" {
		args = append(args, "--proxy-server="+proxyURL)
	}
	if ua := strings.TrimSpace(opts.UserAgent); ua != "" && !strings.ContainsAny(ua, "\r\n") {
		args = append(args, "--user-agent="+ua)
	}
	if !opts.Headed {
		args = append(args, "--headless=new", "--disable-gpu")
	}
	args = append(args, "about:blank")

	cmd := exec.Command(bin, args...)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return BrowserStatus{}, err
	}
	if err := cmd.Start(); err != nil {
		return BrowserStatus{}, fmt.Errorf("failed starting browser: %w", err)
	}

	done := make(chan struct{})
	wsFound := make(chan string, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		for sc.Scan() {
			line := sc.Text()
			if m := devToolsLineRe.FindStringSubmatch(line); len(m) == 2 {
				select {
				case wsFound <- m[1]:
				default:
				}
			}
		}
	}()
	go func() {
		_ = cmd.Wait()
		close(done)
	}()

	var browserWS string
	select {
	case browserWS = <-wsFound:
	case <-done:
		return BrowserStatus{}, errors.New("navegador encerrou antes de abrir o endpoint DevTools")
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		return BrowserStatus{}, errors.New("tempo limite aguardando DevTools do navegador")
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		return BrowserStatus{}, ctx.Err()
	}

	u, err := url.Parse(browserWS)
	if err != nil {
		_ = cmd.Process.Kill()
		return BrowserStatus{}, err
	}
	pageWS, err := discoverPageTargetWS(ctx, "http://"+u.Host)
	if err != nil {
		_ = cmd.Process.Kill()
		return BrowserStatus{}, err
	}

	client, err := DialCDP(ctx, pageWS)
	if err != nil {
		_ = cmd.Process.Kill()
		return BrowserStatus{}, err
	}

	_ = client.Call(ctx, "Page.enable", nil, nil)
	_ = client.Call(ctx, "Runtime.enable", nil, nil)

	sess := &browserSession{
		cmd:       cmd,
		cdp:       client,
		headed:    opts.Headed,
		debugPort: u.Port(),
		profileID: opts.ProfileID,
		proxyURL:  proxyURL,
		done:      done,
	}
	m.mu.Lock()
	m.procs[key] = sess
	m.mu.Unlock()

	if navURL != "" {
		if err := m.Navigate(ctx, key, navURL); err != nil {
			return BrowserStatus{}, err
		}
	}
	return m.Status(ctx, key), nil
}

func discoverPageTargetWS(ctx context.Context, baseURL string) (string, error) {
	client := &http.Client{Timeout: 3 * time.Second}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, "GET", baseURL+"/json/list", nil)
		resp, err := client.Do(req)
		if err == nil {
			var targets []struct {
				Type                 string `json:"type"`
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&targets)
			resp.Body.Close()
			for _, t := range targets {
				if t.Type == "page" && t.WebSocketDebuggerURL != "" {
					return t.WebSocketDebuggerURL, nil
				}
			}
		}
		// Try creating a new page target cleanly via PUT (Chrome 115+).
		newReq, _ := http.NewRequestWithContext(ctx, "PUT", baseURL+"/json/new?about:blank", nil)
		if newResp, nErr := client.Do(newReq); nErr == nil {
			var target struct {
				WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
			}
			_ = json.NewDecoder(newResp.Body).Decode(&target)
			newResp.Body.Close()
			if target.WebSocketDebuggerURL != "" {
				return target.WebSocketDebuggerURL, nil
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	return "", errors.New("nenhuma aba DevTools encontrada")
}

func (m *Manager) Status(ctx context.Context, key string) BrowserStatus {
	bin := FindChromeBinary()
	st := BrowserStatus{
		Available:  bin != "",
		BinaryPath: bin,
		Width:      1280,
		Height:     800,
	}
	sess, ok := m.getSession(key)
	if !ok {
		return st
	}
	st.Running = true
	st.Headed = sess.headed
	meta, err := m.evalPageMeta(ctx, sess.cdp)
	if err == nil {
		st.URL = meta.URL
		st.Title = meta.Title
		if meta.Width > 0 {
			st.Width = meta.Width
		}
		if meta.Height > 0 {
			st.Height = meta.Height
		}
	}
	return st
}

type pageMeta struct {
	URL    string `json:"url"`
	Title  string `json:"title"`
	Width  int    `json:"w"`
	Height int    `json:"h"`
}

func (m *Manager) evalPageMeta(ctx context.Context, cdp *CDPClient) (pageMeta, error) {
	var out pageMeta
	raw, err := m.evalJSON(ctx, cdp, `({url:location.href||'',title:document.title||'',w:window.innerWidth||1280,h:window.innerHeight||800})`)
	if err != nil {
		return out, err
	}
	_ = json.Unmarshal(raw, &out)
	return out, nil
}

func (m *Manager) evalJSON(ctx context.Context, cdp *CDPClient, expr string) (json.RawMessage, error) {
	var resp struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	err := cdp.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"awaitPromise":  true,
		"returnByValue": true,
	}, &resp)
	if err != nil {
		return nil, err
	}
	if resp.ExceptionDetails != nil {
		return nil, errors.New(resp.ExceptionDetails.Text)
	}
	return resp.Result.Value, nil
}

func (m *Manager) ensureSession(ctx context.Context, key string) (*browserSession, error) {
	if sess, ok := m.getSession(key); ok {
		return sess, nil
	}
	if _, err := m.Open(ctx, key, OpenOptions{}); err != nil {
		return nil, err
	}
	sess, ok := m.getSession(key)
	if !ok {
		return nil, errors.New("browser session unavailable")
	}
	return sess, nil
}

func (m *Manager) Navigate(ctx context.Context, key, rawURL string) error {
	clean, err := ValidateBrowserURL(rawURL)
	if err != nil {
		return err
	}
	if clean == "" {
		return errors.New("url is required")
	}
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	if err := sess.cdp.Call(ctx, "Page.navigate", map[string]any{"url": clean}, nil); err != nil {
		return err
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		val, e := m.evalJSON(ctx, sess.cdp, `document.readyState`)
		if e == nil && (strings.Contains(string(val), "interactive") || strings.Contains(string(val), "complete")) {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	return nil
}

func (m *Manager) Back(ctx context.Context, key string) error {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	_, err = m.evalJSON(ctx, sess.cdp, `window.history.back()`)
	return err
}

func (m *Manager) Reload(ctx context.Context, key string) error {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	return sess.cdp.Call(ctx, "Page.reload", map[string]any{"ignoreCache": false}, nil)
}

func (m *Manager) Screenshot(ctx context.Context, key string) (ScreenshotResult, error) {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return ScreenshotResult{}, err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := sess.cdp.Call(ctx, "Page.captureScreenshot", map[string]any{
		"format":  "jpeg",
		"quality": 75,
	}, &shot); err != nil {
		return ScreenshotResult{}, err
	}
	meta, _ := m.evalPageMeta(ctx, sess.cdp)
	if meta.Width == 0 {
		meta.Width = 1280
	}
	if meta.Height == 0 {
		meta.Height = 800
	}
	return ScreenshotResult{
		DataBase64: shot.Data,
		MimeType:   "image/jpeg",
		URL:        meta.URL,
		Title:      meta.Title,
		Width:      meta.Width,
		Height:     meta.Height,
		Headed:     sess.headed,
	}, nil
}

func (m *Manager) Click(ctx context.Context, key string, x, y float64) error {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	for _, kind := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
		params := map[string]any{"type": kind, "x": x, "y": y, "button": "left", "clickCount": 1}
		if kind == "mouseMoved" {
			params["button"] = "none"
			params["clickCount"] = 0
		}
		if err := sess.cdp.Call(ctx, "Input.dispatchMouseEvent", params, nil); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) Scroll(ctx context.Context, key string, dx, dy float64) error {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	return sess.cdp.Call(ctx, "Input.dispatchMouseEvent", map[string]any{
		"type":   "mouseWheel",
		"x":      640,
		"y":      400,
		"deltaX": dx,
		"deltaY": dy,
	}, nil)
}

func (m *Manager) Type(ctx context.Context, key, text string) error {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	return sess.cdp.Call(ctx, "Input.insertText", map[string]any{"text": text}, nil)
}

func (m *Manager) PressKey(ctx context.Context, key, keyName string) error {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return err
	}
	for _, kind := range []string{"keyDown", "keyUp"} {
		if err := sess.cdp.Call(ctx, "Input.dispatchKeyEvent", map[string]any{
			"type": kind,
			"key":  keyName,
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) Evaluate(ctx context.Context, key, script string) (json.RawMessage, error) {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return nil, err
	}
	return m.evalJSON(ctx, sess.cdp, script)
}

func (m *Manager) SnapshotDOM(ctx context.Context, key string) (DOMSnapshot, error) {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return DOMSnapshot{}, err
	}
	js := `(()=>{const els=Array.from(document.querySelectorAll('a,button,input,textarea,select')).slice(0,40).map((e,i)=>({tag:e.tagName.toLowerCase(),type:e.getAttribute('type')||'',text:(e.innerText||e.getAttribute('placeholder')||e.getAttribute('aria-label')||e.value||'').trim().slice(0,80),href:e.getAttribute('href')||'',selector:e.id?('#'+e.id):e.tagName.toLowerCase()+':nth-of-type('+(i+1)+')'}));return {url:location.href||'',title:document.title||'',text_preview:(document.body?.innerText||'').trim().slice(0,4000),elements:els};})()`
	raw, err := m.evalJSON(ctx, sess.cdp, js)
	if err != nil {
		return DOMSnapshot{}, err
	}
	var out DOMSnapshot
	if err := json.Unmarshal(raw, &out); err != nil {
		return DOMSnapshot{}, err
	}
	return out, nil
}

// FillLogin safely populates visible username and password fields without returning credentials.
func (m *Manager) FillLogin(ctx context.Context, key, username, password string) (int, error) {
	sess, err := m.ensureSession(ctx, key)
	if err != nil {
		return 0, err
	}
	userJSON, _ := json.Marshal(username)
	passJSON, _ := json.Marshal(password)
	expr := fmt.Sprintf(`((u,p)=>{let filled=0;const setVal=(el,val)=>{const proto=Object.getPrototypeOf(el);const desc=Object.getOwnPropertyDescriptor(proto,'value');if(desc&&desc.set){desc.set.call(el,val);}else{el.value=val;}el.dispatchEvent(new Event('input',{bubbles:true}));el.dispatchEvent(new Event('change',{bubbles:true}));filled++;};const userEl=document.querySelector('input[type="email"],input[name*="email" i],input[name*="user" i],input[autocomplete="username"],input[type="text"]');if(userEl&&u){setVal(userEl,u);}const passEl=document.querySelector('input[type="password"]');if(passEl&&p){setVal(passEl,p);}return filled;})(%s,%s)`, userJSON, passJSON)
	raw, err := m.evalJSON(ctx, sess.cdp, expr)
	if err != nil {
		return 0, err
	}
	var count int
	_ = json.Unmarshal(raw, &count)
	return count, nil
}

func (m *Manager) Close(ctx context.Context, key string) error {
	m.mu.Lock()
	sess := m.procs[key]
	delete(m.procs, key)
	m.mu.Unlock()
	if sess == nil {
		return nil
	}
	if sess.cdp != nil {
		_ = sess.cdp.Close()
	}
	if sess.cmd != nil && sess.cmd.Process != nil {
		_ = sess.cmd.Process.Kill()
		select {
		case <-sess.done:
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
		}
	}
	return nil
}

func (m *Manager) Shutdown(ctx context.Context) error {
	m.mu.Lock()
	keys := make([]string, 0, len(m.procs))
	for k := range m.procs {
		keys = append(keys, k)
	}
	m.mu.Unlock()
	for _, k := range keys {
		_ = m.Close(ctx, k)
	}
	return nil
}
