package main

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
)

var (
	errPrivateDestination = errors.New("destination is not a public internet address")
	errUnsupportedContent = errors.New("unsupported content type")
)

const (
	fetchMaxBytes       = 3 << 20
	fetchDefaultChars   = 12000
	fetchMaxChars       = 40000
	fetchMaxRedirects   = 5
	fetchUserAgent      = "AgentBot (+https://agentbot.chat)"
	fetchRequestTimeout = 20 * time.Second
)

type fetchedPage struct {
	URL         string `json:"url"`
	Title       string `json:"title"`
	ContentType string `json:"content_type"`
	Text        string `json:"text"`
	Truncated   bool   `json:"truncated"`
}

// lookupNetIP is replaceable in tests; production always uses the system resolver.
var lookupNetIP = net.DefaultResolver.LookupNetIP

// validateFetchURL accepts only absolute http(s) URLs on default ports without
// credentials. Literal IPs must be public; hostnames are re-checked at dial
// time against every resolved address, which also covers DNS rebinding and
// redirects.
func validateFetchURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || len(raw) > 2048 {
		return nil, errInvalid
	}
	if port := u.Port(); port != "" && !((u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80")) {
		return nil, errPrivateDestination
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || !strings.Contains(host, ".") && net.ParseIP(host) == nil {
		return nil, errPrivateDestination
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !publicIP(ip) {
		return nil, errPrivateDestination
	}
	u.Fragment = ""
	return u, nil
}

func fetchClient() *http.Client {
	dial := func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil || (port != "443" && port != "80") {
			return nil, errPrivateDestination
		}
		ips, err := lookupNetIP(ctx, "ip", host)
		if err != nil || len(ips) == 0 {
			return nil, errors.New("DNS resolution failed")
		}
		for _, ip := range ips {
			if !publicIP(ip) {
				return nil, errPrivateDestination
			}
		}
		var last error
		for _, ip := range ips {
			conn, err := (&net.Dialer{Timeout: 8 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			last = err
		}
		return nil, last
	}
	return &http.Client{
		Timeout: fetchRequestTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= fetchMaxRedirects {
				return errors.New("too many redirects")
			}
			if _, err := validateFetchURL(req.URL.String()); err != nil {
				return err
			}
			return nil
		},
		Transport: &http.Transport{
			Proxy: nil, ForceAttemptHTTP2: true, DialContext: dial,
			TLSHandshakeTimeout: 8 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
			MaxResponseHeaderBytes: 64 << 10, DisableCompression: false,
		},
	}
}

var fetchHTTPClient = fetchClient

func fetchPublicPage(ctx context.Context, raw string, maxChars int) (fetchedPage, error) {
	if maxChars <= 0 {
		maxChars = fetchDefaultChars
	}
	if maxChars > fetchMaxChars {
		maxChars = fetchMaxChars
	}
	target, err := validateFetchURL(raw)
	if err != nil {
		return fetchedPage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return fetchedPage{}, errInvalid
	}
	req.Header.Set("User-Agent", fetchUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,application/json;q=0.8,*/*;q=0.1")
	req.Header.Set("Accept-Language", "pt-BR,pt;q=0.9,en;q=0.8")
	resp, err := fetchHTTPClient().Do(req)
	if err != nil {
		if errors.Is(err, errPrivateDestination) {
			return fetchedPage{}, errPrivateDestination
		}
		return fetchedPage{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fetchedPage{}, errors.New("HTTP " + resp.Status)
	}
	mediaType, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	body, err := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBytes+1))
	if err != nil {
		return fetchedPage{}, err
	}
	truncated := len(body) > fetchMaxBytes
	if truncated {
		body = body[:fetchMaxBytes]
	}
	if mediaType == "" {
		mediaType, _, _ = mime.ParseMediaType(http.DetectContentType(body))
	}
	page := fetchedPage{URL: resp.Request.URL.String(), ContentType: mediaType}
	switch {
	case mediaType == "text/html" || mediaType == "application/xhtml+xml":
		page.Title, page.Text = extractHTMLText(body)
	case strings.HasPrefix(mediaType, "text/") || mediaType == "application/json" || strings.HasSuffix(mediaType, "+json") || mediaType == "application/xml" || strings.HasSuffix(mediaType, "+xml"):
		if !utf8.Valid(body) {
			body = []byte(strings.ToValidUTF8(string(body), "�"))
		}
		page.Text = strings.TrimSpace(string(body))
	default:
		return fetchedPage{}, errUnsupportedContent
	}
	runes := []rune(page.Text)
	if len(runes) > maxChars {
		page.Text = string(runes[:maxChars])
		truncated = true
	}
	page.Truncated = truncated
	page.Title = truncateUTF8Prefix(strings.TrimSpace(page.Title), 300)
	return page, nil
}

var skippedHTMLElements = map[string]bool{
	"script": true, "style": true, "noscript": true, "template": true, "svg": true, "canvas": true,
	"iframe": true, "object": true, "embed": true, "nav": true, "footer": true, "form": true, "button": true, "title": true,
}

var blockHTMLElements = map[string]bool{
	"p": true, "div": true, "section": true, "article": true, "main": true, "header": true, "aside": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "li": true, "ul": true, "ol": true,
	"tr": true, "table": true, "br": true, "pre": true, "blockquote": true, "figcaption": true, "dt": true, "dd": true,
}

// extractHTMLText keeps readable text and headings, dropping scripts, styles,
// navigation and forms. Output is plain text: markup is never forwarded.
func extractHTMLText(body []byte) (string, string) {
	doc, err := html.Parse(strings.NewReader(string(body)))
	if err != nil {
		return "", ""
	}
	var title string
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			// The title is captured as metadata and then skipped as body text.
			if n.Data == "title" && title == "" && n.FirstChild != nil {
				title = strings.Join(strings.Fields(n.FirstChild.Data), " ")
			}
			if skippedHTMLElements[n.Data] {
				return
			}
			if strings.HasPrefix(n.Data, "h") && len(n.Data) == 2 && n.Data[1] >= '1' && n.Data[1] <= '6' {
				b.WriteString("\n\n" + strings.Repeat("#", int(n.Data[1]-'0')) + " ")
			} else if n.Data == "li" {
				b.WriteString("\n- ")
			} else if blockHTMLElements[n.Data] {
				b.WriteString("\n")
			}
		}
		if n.Type == html.TextNode {
			if text := strings.Join(strings.Fields(n.Data), " "); text != "" {
				b.WriteString(text)
				b.WriteString(" ")
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
		if n.Type == html.ElementNode && blockHTMLElements[n.Data] {
			b.WriteString("\n")
		}
	}
	walk(doc)
	lines := strings.Split(b.String(), "\n")
	out := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || line == "-" {
			if !blank && len(out) > 0 {
				out = append(out, "")
			}
			blank = true
			continue
		}
		blank = false
		out = append(out, line)
	}
	return title, strings.TrimSpace(strings.Join(out, "\n"))
}

// safeCitationURL mirrors the web client's rules for links shown to users.
func safeCitationURL(raw string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || len(raw) > 2048 {
		return "", false
	}
	return u.String(), true
}
