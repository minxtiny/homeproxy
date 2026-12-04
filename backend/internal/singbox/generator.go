package singbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"

	"homeproxy/internal/model"
)

const defaultShadowsocksMethod = "aes-128-gcm"

// Config represents the top-level sing-box 1.14+ JSON configuration.
type Config struct {
	Log       LogConfig   `json:"log"`
	DNS       DNSConfig   `json:"dns"`
	Inbounds  []Inbound   `json:"inbounds"`
	Outbounds []Outbound  `json:"outbounds"`
	Route     RouteConfig `json:"route"`
}

type LogConfig struct {
	Level     string `json:"level"`
	Timestamp bool   `json:"timestamp"`
}

type DNSConfig struct {
	Servers []DNSServer `json:"servers"`
	Final   string      `json:"final"`
}

type DNSServer struct {
	Tag    string `json:"tag"`
	Type   string `json:"type"`
	Server string `json:"server"`
}

type Inbound struct {
	Type       string      `json:"type"`
	Tag        string      `json:"tag"`
	Listen     string      `json:"listen"`
	ListenPort int         `json:"listen_port"`
	Method     string      `json:"method,omitempty"`
	Password   string      `json:"password,omitempty"`
	Users      []VLESSUser `json:"users,omitempty"`
}

type VLESSUser struct {
	UUID string `json:"uuid"`
}

type Outbound struct {
	Type       string `json:"type"`
	Tag        string `json:"tag"`
	Server     string `json:"server,omitempty"`
	ServerPort int    `json:"server_port,omitempty"`
	Version    string `json:"version,omitempty"`
	Username   string `json:"username,omitempty"`
	Password   string `json:"password,omitempty"`
}

type RouteConfig struct {
	Rules                 []RouteRule `json:"rules"`
	Final                 string      `json:"final"`
	DefaultDomainResolver string      `json:"default_domain_resolver"`
}

type RouteRule struct {
	Action   string   `json:"action,omitempty"`
	Inbound  []string `json:"inbound,omitempty"`
	Protocol string   `json:"protocol,omitempty"`
	Outbound string   `json:"outbound,omitempty"`
}

// InboundTag returns the deterministic sing-box inbound tag for a listen port.
func InboundTag(listenPort int) string {
	return fmt.Sprintf("in-%d", listenPort)
}

// OutboundTag returns the deterministic sing-box outbound tag for an upstream ID.
func OutboundTag(upstreamID string) string {
	return fmt.Sprintf("out-%s", upstreamID)
}

// GenerateConfig compiles enabled PortMappings and their referenced UpstreamProxies
// into a sing-box 1.14+ JSON configuration.
func GenerateConfig(mappings []model.PortMapping, upstreams map[string]model.UpstreamProxy) ([]byte, error) {
	inbounds := make([]Inbound, 0, len(mappings))
	outbounds := make([]Outbound, 0, len(mappings)+1)
	seenOutbounds := make(map[string]bool)

	rules := []RouteRule{
		{Action: "sniff"},
		{Protocol: "dns", Action: "hijack-dns"},
	}

	for _, m := range mappings {
		if !m.Enabled {
			continue
		}
		if !model.IsValidPort(m.ListenPort) {
			return nil, fmt.Errorf("mapping %q has invalid listen_port %d", m.ID, m.ListenPort)
		}
		if !model.IsValidInboundType(m.InboundType) {
			return nil, fmt.Errorf("mapping %q has unsupported inbound_type %q", m.ID, m.InboundType)
		}
		if m.Credential == "" {
			return nil, fmt.Errorf("mapping %q has empty credential", m.ID)
		}

		inTag := InboundTag(m.ListenPort)
		inbounds = append(inbounds, buildInbound(m, inTag))

		outTag := "direct"
		if m.UpstreamID != "" {
			u, ok := upstreams[m.UpstreamID]
			if !ok {
				return nil, fmt.Errorf("mapping %q references missing upstream %q", m.ID, m.UpstreamID)
			}
			if !model.IsValidProtocol(u.Protocol) || !model.IsValidPort(u.Port) || u.Host == "" {
				return nil, fmt.Errorf("upstream %q has invalid endpoint configuration", u.ID)
			}
			outTag = OutboundTag(u.ID)
			if !seenOutbounds[u.ID] {
				seenOutbounds[u.ID] = true
				outbounds = append(outbounds, buildOutbound(u, outTag))
			}
		}

		if m.BlockQUIC {
			rules = append(rules, RouteRule{
				Inbound:  []string{inTag},
				Protocol: "quic",
				Action:   "reject",
			})
		}
		rules = append(rules, RouteRule{
			Inbound:  []string{inTag},
			Outbound: outTag,
		})
	}

	outbounds = append(outbounds, Outbound{
		Type: "direct",
		Tag:  "direct",
	})

	cfg := Config{
		Log: LogConfig{
			Level:     "info",
			Timestamp: true,
		},
		DNS: DNSConfig{
			Servers: []DNSServer{
				{
					Tag:    "dns-tcp",
					Type:   "tcp",
					Server: "1.1.1.1",
				},
			},
			Final: "dns-tcp",
		},
		Inbounds:  inbounds,
		Outbounds: outbounds,
		Route: RouteConfig{
			Rules:                 rules,
			Final:                 "direct",
			DefaultDomainResolver: "dns-tcp",
		},
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal sing-box config: %w", err)
	}
	return append(data, '\n'), nil
}

func buildInbound(m model.PortMapping, tag string) Inbound {
	in := Inbound{
		Type:       m.InboundType,
		Tag:        tag,
		Listen:     "::",
		ListenPort: m.ListenPort,
	}
	switch m.InboundType {
	case model.InboundShadowsocks:
		method := m.Method
		if method == "" {
			method = defaultShadowsocksMethod
		}
		in.Method = method
		in.Password = m.Credential
	case model.InboundVLESS:
		in.Users = []VLESSUser{{UUID: m.Credential}}
	}
	return in
}

func buildOutbound(u model.UpstreamProxy, tag string) Outbound {
	outType := u.Protocol
	var version string
	if u.Protocol == model.ProtocolSOCKS5 {
		outType = "socks"
		version = "5"
	}
	return Outbound{
		Type:       outType,
		Tag:        tag,
		Server:     u.Host,
		ServerPort: u.Port,
		Version:    version,
		Username:   u.Username,
		Password:   u.Password,
	}
}

// WriteAndValidate writes config data to a temporary file, validates it with
// `sing-box check -c <tmp>`, and atomically replaces configPath only on success.
func WriteAndValidate(ctx context.Context, singboxBin string, configPath string, data []byte) error {
	if singboxBin == "" {
		singboxBin = "sing-box"
	}
	if configPath == "" {
		return fmt.Errorf("configPath is required")
	}

	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	tmpFile, err := os.CreateTemp(dir, ".singbox-check-*.json")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpPath := tmpFile.Name()
	keepTmp := false
	defer func() {
		if !keepTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp config: %w", err)
	}

	var stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, singboxBin, "check", "-c", tmpPath)
	cmd.Stdout = &stderr
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("sing-box check failed: %w (%s)", err, bytes.TrimSpace(stderr.Bytes()))
	}

	// Restrict permissions since config may contain upstream proxy credentials.
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		return fmt.Errorf("chmod temp config: %w", err)
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		return fmt.Errorf("replace config file: %w", err)
	}
	keepTmp = true
	return nil
}
