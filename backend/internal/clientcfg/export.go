package clientcfg

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"homeproxy/internal/model"
)

const defaultShadowsocksMethod = "aes-128-gcm"

// ExportResult contains both the share URI and a ready-to-import sing-box TUN config.
type ExportResult struct {
	ShareURL      string          `json:"share_url"`
	SingboxConfig json.RawMessage `json:"singbox_config"`
	Filename      string          `json:"filename"`
}

// Export generates a standard share link (ss:// or vless://) and a complete
// sing-box 1.14+ client TUN configuration for the given PortMapping.
func Export(m model.PortMapping, serverHost string) (*ExportResult, error) {
	serverHost = strings.TrimSpace(serverHost)
	if serverHost == "" {
		return nil, fmt.Errorf("serverHost is required")
	}
	if !model.IsValidPort(m.ListenPort) {
		return nil, fmt.Errorf("invalid listen_port %d", m.ListenPort)
	}
	if !model.IsValidInboundType(m.InboundType) {
		return nil, fmt.Errorf("unsupported inbound_type %q", m.InboundType)
	}
	if strings.TrimSpace(m.Credential) == "" {
		return nil, fmt.Errorf("credential is required")
	}

	name := m.Name
	if name == "" {
		name = fmt.Sprintf("homeproxy-%d", m.ListenPort)
	}

	shareURL, err := buildShareURL(m, serverHost, name)
	if err != nil {
		return nil, err
	}

	cfgBytes, err := buildClientTUNConfig(m, serverHost)
	if err != nil {
		return nil, err
	}

	return &ExportResult{
		ShareURL:      shareURL,
		SingboxConfig: json.RawMessage(cfgBytes),
		Filename:      fmt.Sprintf("homeproxy-%d.json", m.ListenPort),
	}, nil
}

func buildShareURL(m model.PortMapping, serverHost, name string) (string, error) {
	hostPort := net.JoinHostPort(serverHost, strconv.Itoa(m.ListenPort))
	fragment := url.PathEscape(name)

	switch m.InboundType {
	case model.InboundShadowsocks:
		method := m.Method
		if method == "" {
			method = defaultShadowsocksMethod
		}
		userInfo := base64.RawURLEncoding.EncodeToString([]byte(method + ":" + m.Credential))
		return fmt.Sprintf("ss://%s@%s#%s", userInfo, hostPort, fragment), nil

	case model.InboundVLESS:
		u := url.URL{
			Scheme:   "vless",
			User:     url.User(m.Credential),
			Host:     hostPort,
			RawQuery: "encryption=none&type=tcp",
			Fragment: name,
		}
		return u.String(), nil

	default:
		return "", fmt.Errorf("unsupported inbound_type %q", m.InboundType)
	}
}

func buildClientTUNConfig(m model.PortMapping, serverHost string) ([]byte, error) {
	var proxyOutbound map[string]any
	switch m.InboundType {
	case model.InboundShadowsocks:
		method := m.Method
		if method == "" {
			method = defaultShadowsocksMethod
		}
		proxyOutbound = map[string]any{
			"type":        "shadowsocks",
			"tag":         "proxy",
			"server":      serverHost,
			"server_port": m.ListenPort,
			"method":      method,
			"password":    m.Credential,
		}
	case model.InboundVLESS:
		proxyOutbound = map[string]any{
			"type":        "vless",
			"tag":         "proxy",
			"server":      serverHost,
			"server_port": m.ListenPort,
			"uuid":        m.Credential,
		}
	default:
		return nil, fmt.Errorf("unsupported inbound_type %q", m.InboundType)
	}

	cfg := map[string]any{
		"log": map[string]any{
			"level":     "info",
			"timestamp": true,
		},
		"dns": map[string]any{
			"servers": []map[string]any{
				{
					"tag":    "dns-remote",
					"type":   "tcp",
					"server": "1.1.1.1",
					"detour": "proxy",
				},
				{
					"tag":    "dns-direct",
					"type":   "udp",
					"server": "223.5.5.5",
				},
			},
			"final": "dns-remote",
		},
		"inbounds": []map[string]any{
			{
				"type":         "tun",
				"tag":          "tun-in",
				"address":      []string{"172.19.0.1/30"},
				"auto_route":   true,
				"strict_route": true,
			},
		},
		"outbounds": []map[string]any{
			proxyOutbound,
			{
				"type": "direct",
				"tag":  "direct",
			},
		},
		"route": map[string]any{
			"rules": []map[string]any{
				{"action": "sniff"},
				{"protocol": "dns", "action": "hijack-dns"},
				{"ip_is_private": true, "outbound": "direct"},
			},
			"final":                   "proxy",
			"auto_detect_interface":   true,
			"default_domain_resolver": "dns-direct",
		},
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal client tun config: %w", err)
	}
	return append(data, '\n'), nil
}
