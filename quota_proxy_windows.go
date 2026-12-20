package main

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
	"golang.org/x/sys/windows/registry"
)

// ProxyServer may be a single host:port or a list of protocol-specific proxies.
func httpsProxyServer(server string) string {
	if !strings.Contains(server, "=") {
		return strings.TrimSpace(server)
	}
	for _, entry := range strings.Split(server, ";") {
		protocol, addr, ok := strings.Cut(entry, "=")
		if ok && strings.EqualFold(strings.TrimSpace(protocol), "https") {
			return strings.TrimSpace(addr)
		}
	}
	return ""
}

func quotaProxy(req *http.Request) (*url.URL, error) {
	// Only remote HTTPS endpoints need a proxy. Keep local RPCs on loopback.
	if req.URL.Scheme != "https" {
		return nil, nil
	}
	cfg := httpproxy.FromEnvironment()
	if cfg.HTTPSProxy == "" {
		key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
		if err != nil {
			return nil, nil
		}
		defer key.Close()
		enabled, _, _ := key.GetIntegerValue("ProxyEnable")
		if enabled == 0 {
			return nil, nil
		}
		server, _, _ := key.GetStringValue("ProxyServer")
		bypass, _, _ := key.GetStringValue("ProxyOverride")
		cfg.HTTPSProxy = httpsProxyServer(server)
		cfg.NoProxy += "," + strings.ReplaceAll(bypass, ";", ",")
	}
	return cfg.ProxyFunc()(req.URL)
}

func newQuotaClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = quotaProxy
	return &http.Client{
		Transport:     transport,
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
