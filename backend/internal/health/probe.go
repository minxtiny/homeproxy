package health

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"homeproxy/internal/model"
)

const (
	DefaultProbeURL = "https://api.ipify.org?format=json"
	defaultTimeout  = 10 * time.Second
	maxBodyBytes    = 64 * 1024
)

// ProbeResult holds the outcome of a single upstream proxy health check.
type ProbeResult struct {
	Healthy   bool   `json:"healthy"`
	ExitIP    string `json:"exit_ip,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
	CheckedAt int64  `json:"checked_at"`
}

// Prober dials an external IP echo endpoint through an UpstreamProxy.
type Prober struct {
	ProbeURL string
	Timeout  time.Duration
}

// NewProber creates a Prober using probeURL (defaults to DefaultProbeURL if empty).
func NewProber(probeURL string) *Prober {
	if strings.TrimSpace(probeURL) == "" {
		probeURL = DefaultProbeURL
	}
	return &Prober{
		ProbeURL: probeURL,
		Timeout:  defaultTimeout,
	}
}

// Check tests connectivity through u and returns the detected exit IP and latency.
// Any returned error message is sanitized so proxy credentials are never exposed.
func (p *Prober) Check(ctx context.Context, u model.UpstreamProxy) ProbeResult {
	checkedAt := time.Now().Unix()
	if !model.IsValidProtocol(u.Protocol) || u.Host == "" || !model.IsValidPort(u.Port) {
		return ProbeResult{
			Healthy:   false,
			Error:     "invalid upstream proxy configuration",
			CheckedAt: checkedAt,
		}
	}

	timeout := p.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	transport, err := p.buildTransport(u, timeout)
	if err != nil {
		return ProbeResult{
			Healthy:   false,
			Error:     sanitizeError(err, u.Username, u.Password),
			CheckedAt: checkedAt,
		}
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.ProbeURL, nil)
	if err != nil {
		return ProbeResult{
			Healthy:   false,
			Error:     sanitizeError(err, u.Username, u.Password),
			CheckedAt: checkedAt,
		}
	}

	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return ProbeResult{
			Healthy:   false,
			LatencyMs: latency,
			Error:     sanitizeError(err, u.Username, u.Password),
			CheckedAt: checkedAt,
		}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return ProbeResult{
			Healthy:   false,
			LatencyMs: latency,
			Error:     "failed to read probe response",
			CheckedAt: checkedAt,
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ProbeResult{
			Healthy:   false,
			LatencyMs: latency,
			Error:     fmt.Sprintf("probe endpoint returned HTTP %d", resp.StatusCode),
			CheckedAt: checkedAt,
		}
	}

	exitIP := extractIP(body)
	if exitIP == "" {
		return ProbeResult{
			Healthy:   false,
			LatencyMs: latency,
			Error:     "probe response did not contain a valid IP",
			CheckedAt: checkedAt,
		}
	}

	return ProbeResult{
		Healthy:   true,
		ExitIP:    exitIP,
		LatencyMs: latency,
		CheckedAt: checkedAt,
	}
}

func (p *Prober) buildTransport(u model.UpstreamProxy, timeout time.Duration) (*http.Transport, error) {
	switch u.Protocol {
	case model.ProtocolHTTP:
		proxyURL := &url.URL{
			Scheme: "http",
			Host:   net.JoinHostPort(u.Host, strconv.Itoa(u.Port)),
		}
		if u.Username != "" {
			proxyURL.User = url.UserPassword(u.Username, u.Password)
		}
		return &http.Transport{
			Proxy:                 http.ProxyURL(proxyURL),
			DialContext:           (&net.Dialer{Timeout: timeout}).DialContext,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			DisableKeepAlives:     true,
		}, nil

	case model.ProtocolSOCKS5:
		dialer := newSOCKS5Dialer(net.JoinHostPort(u.Host, strconv.Itoa(u.Port)), u.Username, u.Password, timeout)
		return &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			DisableKeepAlives:     true,
		}, nil

	default:
		return nil, fmt.Errorf("unsupported protocol %q", u.Protocol)
	}
}

func extractIP(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if ip := net.ParseIP(trimmed); ip != nil {
		return ip.String()
	}

	var payload struct {
		IP string `json:"ip"`
	}
	if err := json.Unmarshal(body, &payload); err == nil {
		if ip := net.ParseIP(strings.TrimSpace(payload.IP)); ip != nil {
			return ip.String()
		}
	}
	return ""
}

func sanitizeError(err error, username, password string) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if password != "" {
		msg = strings.ReplaceAll(msg, password, "***")
		msg = strings.ReplaceAll(msg, url.QueryEscape(password), "***")
	}
	if username != "" {
		msg = strings.ReplaceAll(msg, username+":***", "***:***")
	}
	return msg
}

type socks5Dialer struct {
	proxyAddr string
	username  string
	password  string
	timeout   time.Duration
}

func newSOCKS5Dialer(proxyAddr, username, password string, timeout time.Duration) *socks5Dialer {
	return &socks5Dialer{
		proxyAddr: proxyAddr,
		username:  username,
		password:  password,
		timeout:   timeout,
	}
}

// DialContext connects to network/addr via RFC 1928 SOCKS5 (with optional RFC 1929 auth).
func (d *socks5Dialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if network != "tcp" && network != "tcp4" && network != "tcp6" {
		return nil, fmt.Errorf("socks5 dialer only supports tcp, got %s", network)
	}

	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("invalid target address: %w", err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || !model.IsValidPort(port) {
		return nil, fmt.Errorf("invalid target port %q", portStr)
	}

	conn, err := (&net.Dialer{Timeout: d.timeout}).DialContext(ctx, "tcp", d.proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("dial socks5 proxy: %w", err)
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	if err := d.handshake(conn, host, port); err != nil {
		_ = conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func (d *socks5Dialer) handshake(conn net.Conn, host string, port int) error {
	methods := []byte{0x00} // No auth
	if d.username != "" {
		methods = []byte{0x00, 0x02} // No auth or username/password
	}

	greeting := append([]byte{0x05, byte(len(methods))}, methods...)
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("socks5 greeting write: %w", err)
	}

	var choice [2]byte
	if _, err := io.ReadFull(conn, choice[:]); err != nil {
		return fmt.Errorf("socks5 greeting read: %w", err)
	}
	if choice[0] != 0x05 {
		return errors.New("invalid socks5 version response")
	}

	switch choice[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		if err := d.authenticate(conn); err != nil {
			return err
		}
	default:
		return errors.New("socks5 proxy rejected authentication methods")
	}

	req := make([]byte, 0, 7+len(host))
	req = append(req, 0x05, 0x01, 0x00) // VER=5, CMD=CONNECT, RSV=0
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("target hostname too long")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	req = append(req, byte(port>>8), byte(port))

	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("socks5 connect write: %w", err)
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fmt.Errorf("socks5 connect read: %w", err)
	}
	if hdr[1] != 0x00 {
		return fmt.Errorf("socks5 connect failed with reply code 0x%02x", hdr[1])
	}

	var addrLen int
	switch hdr[3] {
	case 0x01:
		addrLen = 4
	case 0x04:
		addrLen = 16
	case 0x03:
		var ln [1]byte
		if _, err := io.ReadFull(conn, ln[:]); err != nil {
			return fmt.Errorf("socks5 addr len read: %w", err)
		}
		addrLen = int(ln[0])
	default:
		return fmt.Errorf("unknown socks5 address type 0x%02x", hdr[3])
	}

	discard := make([]byte, addrLen+2) // bound addr + 2-byte port
	if _, err := io.ReadFull(conn, discard); err != nil {
		return fmt.Errorf("socks5 bound addr read: %w", err)
	}
	return nil
}

func (d *socks5Dialer) authenticate(conn net.Conn) error {
	if len(d.username) > 255 || len(d.password) > 255 {
		return errors.New("socks5 credentials exceed 255 bytes")
	}
	buf := make([]byte, 0, 3+len(d.username)+len(d.password))
	buf = append(buf, 0x01, byte(len(d.username)))
	buf = append(buf, d.username...)
	buf = append(buf, byte(len(d.password)))
	buf = append(buf, d.password...)

	if _, err := conn.Write(buf); err != nil {
		return fmt.Errorf("socks5 auth write: %w", err)
	}

	var resp [2]byte
	if _, err := io.ReadFull(conn, resp[:]); err != nil {
		return fmt.Errorf("socks5 auth read: %w", err)
	}
	if resp[1] != 0x00 {
		return errors.New("socks5 authentication failed")
	}
	return nil
}
