// Package installconfig defines safe listener defaults for standalone installations.
package installconfig

import (
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
)

type Runtime struct{ Mode, Address, Environment string }

func Resolve(mode, environment, address string, oidcConfigured bool) (Runtime, error) {
	var out Runtime
	mode = strings.ToLower(strings.TrimSpace(mode))
	environment = strings.ToLower(strings.TrimSpace(environment))
	address = strings.TrimSpace(address)
	if environment == "" {
		environment = "development"
	}
	if environment != "development" && environment != "production" && environment != "test" {
		return out, errors.New("unsupported environment")
	}
	if mode == "" {
		if environment == "production" {
			mode = "cloud"
		} else if oidcConfigured {
			mode = "hybrid"
		} else {
			mode = "local"
		}
	}
	if mode != "local" && mode != "hybrid" && mode != "cloud" {
		return out, errors.New("unsupported runtime mode")
	}
	if mode == "cloud" && !oidcConfigured {
		return out, errors.New("cloud mode requires explicit OIDC configuration")
	}
	if mode == "hybrid" && !oidcConfigured {
		return out, errors.New("hybrid mode requires explicit OIDC configuration")
	}
	local := mode != "cloud" || environment != "production"
	if address == "" {
		address = "3100"
	}
	if !strings.Contains(address, ":") {
		address = ":" + address
	}
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return out, errors.New("invalid listen address")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return out, errors.New("invalid listen port")
	}
	if local {
		if host == "" {
			host = "127.0.0.1"
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return out, errors.New("only production cloud mode permits a non-loopback listener")
		}
	}
	return Runtime{Mode: mode, Address: net.JoinHostPort(host, port), Environment: environment}, nil
}

// DirectLocalRequest restricts the passwordless local operator entry to
// direct loopback requests. It is not an authentication method for proxies.
func DirectLocalRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	remote, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !loopbackIP(remote) {
		return false
	}
	host := r.Host
	if h, _, e := net.SplitHostPort(host); e == nil {
		host = h
	} else if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	if !strings.EqualFold(host, "localhost") && !loopbackIP(host) {
		return false
	}
	for name := range r.Header {
		n := strings.ToLower(name)
		if n == "forwarded" || n == "via" || n == "x-real-ip" || n == "cf-connecting-ip" || strings.HasPrefix(n, "x-forwarded-") {
			return false
		}
	}
	return true
}

func loopbackIP(host string) bool { ip := net.ParseIP(host); return ip != nil && ip.IsLoopback() }
