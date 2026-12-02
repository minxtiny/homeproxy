package model

// Supported upstream proxy protocols.
const (
	ProtocolHTTP   = "http"
	ProtocolSOCKS5 = "socks5"
)

// Supported inbound proxy protocols for client connections.
const (
	InboundShadowsocks = "shadowsocks"
	InboundVLESS       = "vless"
)

// Upstream health statuses.
const (
	UpstreamStatusUnknown   = "unknown"
	UpstreamStatusHealthy   = "healthy"
	UpstreamStatusUnhealthy = "unhealthy"
)

// UpstreamProxy represents an upstream proxy server (e.g. IPRoyal HTTP/SOCKS5 endpoint).
type UpstreamProxy struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Protocol      string `json:"protocol"` // "http" | "socks5"
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username,omitempty"`
	Password      string `json:"password,omitempty"`
	Status        string `json:"status"` // "unknown" | "healthy" | "unhealthy"
	ExitIP        string `json:"exit_ip,omitempty"`
	LatencyMs     int64  `json:"latency_ms,omitempty"`
	LastCheckedAt int64  `json:"last_checked_at,omitempty"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

// PortMapping binds a local sing-box inbound port to a specific upstream proxy.
type PortMapping struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ListenPort  int    `json:"listen_port"`
	InboundType string `json:"inbound_type"` // "shadowsocks" | "vless"
	Credential  string `json:"credential"`   // Shadowsocks password or VLESS UUID
	Method      string `json:"method,omitempty"` // Shadowsocks cipher (e.g. "2022-blake3-aes-128-gcm" or "aes-128-gcm")
	UpstreamID  string `json:"upstream_id"`
	Enabled     bool   `json:"enabled"`
	BlockQUIC   bool   `json:"block_quic"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
}

// ServiceStatus describes the runtime state of the managed sing-box process.
type ServiceStatus struct {
	Running        bool   `json:"running"`
	PID            int    `json:"pid,omitempty"`
	ConfigPath     string `json:"config_path"`
	LastError      string `json:"last_error,omitempty"`
	ActiveMappings int    `json:"active_mappings"`
}

// IsValidProtocol reports whether p is a supported upstream proxy protocol.
func IsValidProtocol(p string) bool {
	return p == ProtocolHTTP || p == ProtocolSOCKS5
}

// IsValidInboundType reports whether t is a supported inbound protocol.
func IsValidInboundType(t string) bool {
	return t == InboundShadowsocks || t == InboundVLESS
}

// IsValidPort reports whether port is within the valid TCP/UDP port range [1, 65535].
func IsValidPort(port int) bool {
	return port >= 1 && port <= 65535
}
