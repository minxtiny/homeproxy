package upstream

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"homeproxy/internal/model"
)

// ParseError describes a validation or syntax failure on a single input line.
type ParseError struct {
	Line    int    `json:"line"`
	Message string `json:"message"`
}

// BatchParseResult holds parsed upstream proxies and per-line errors.
type BatchParseResult struct {
	Proxies []model.UpstreamProxy `json:"proxies"`
	Errors  []ParseError          `json:"errors,omitempty"`
}

// ParseBatch parses multi-line proxy pool text into UpstreamProxy entries.
// Supported line formats:
//   - http://[user:pass@]host:port
//   - socks5://[user:pass@]host:port
//   - host:port:username:password
//   - host:port
//
// Blank lines and lines starting with '#' are skipped.
// defaultProtocol is used for non-URI lines and defaults to "http" when empty.
func ParseBatch(input string, defaultProtocol string) BatchParseResult {
	if defaultProtocol == "" {
		defaultProtocol = model.ProtocolHTTP
	}

	var result BatchParseResult
	lines := strings.Split(input, "\n")

	for i, rawLine := range lines {
		lineNum := i + 1
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		proxy, err := ParseLine(line, defaultProtocol)
		if err != nil {
			result.Errors = append(result.Errors, ParseError{
				Line:    lineNum,
				Message: err.Error(),
			})
			continue
		}
		result.Proxies = append(result.Proxies, *proxy)
	}

	return result
}

// ParseLine parses a single proxy specification line.
func ParseLine(line string, defaultProtocol string) (*model.UpstreamProxy, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil, fmt.Errorf("empty proxy line")
	}

	if strings.Contains(line, "://") {
		return parseURI(line)
	}

	if defaultProtocol == "" {
		defaultProtocol = model.ProtocolHTTP
	}
	if !model.IsValidProtocol(defaultProtocol) {
		return nil, fmt.Errorf("unsupported default protocol %q (must be http or socks5)", defaultProtocol)
	}

	return parseColonSeparated(line, defaultProtocol)
}

func parseURI(raw string) (*model.UpstreamProxy, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid proxy URI")
	}

	protocol := strings.ToLower(u.Scheme)
	if !model.IsValidProtocol(protocol) {
		return nil, fmt.Errorf("unsupported protocol %q (must be http or socks5)", u.Scheme)
	}

	host := u.Hostname()
	if !isValidHost(host) {
		return nil, fmt.Errorf("invalid or missing host")
	}

	portStr := u.Port()
	if portStr == "" {
		return nil, fmt.Errorf("missing port")
	}
	port, err := parsePort(portStr)
	if err != nil {
		return nil, err
	}

	var username, password string
	if u.User != nil {
		username = u.User.Username()
		password, _ = u.User.Password()
	}

	return &model.UpstreamProxy{
		Name:     fmt.Sprintf("%s:%d", host, port),
		Protocol: protocol,
		Host:     host,
		Port:     port,
		Username: username,
		Password: password,
		Status:   model.UpstreamStatusUnknown,
	}, nil
}

func parseColonSeparated(line string, protocol string) (*model.UpstreamProxy, error) {
	host, rest, err := splitHost(line)
	if err != nil {
		return nil, err
	}

	parts := strings.SplitN(rest, ":", 3)
	switch len(parts) {
	case 1:
		// host:port
		port, err := parsePort(parts[0])
		if err != nil {
			return nil, err
		}
		return &model.UpstreamProxy{
			Name:     fmt.Sprintf("%s:%d", host, port),
			Protocol: protocol,
			Host:     host,
			Port:     port,
			Status:   model.UpstreamStatusUnknown,
		}, nil

	case 3:
		// host:port:username:password
		port, err := parsePort(parts[0])
		if err != nil {
			return nil, err
		}
		username := parts[1]
		password := parts[2]
		if username == "" || password == "" {
			return nil, fmt.Errorf("username and password must be non-empty in host:port:user:pass format")
		}
		return &model.UpstreamProxy{
			Name:     fmt.Sprintf("%s:%d", host, port),
			Protocol: protocol,
			Host:     host,
			Port:     port,
			Username: username,
			Password: password,
			Status:   model.UpstreamStatusUnknown,
		}, nil

	default:
		// e.g. host:port:username (missing password)
		return nil, fmt.Errorf("invalid format: expected host:port or host:port:user:pass")
	}
}

// splitHost extracts the host (supporting bracketed IPv6 like [::1]:8080) and returns the remaining ":..." substring without the leading colon.
func splitHost(line string) (host string, rest string, err error) {
	if strings.HasPrefix(line, "[") {
		end := strings.Index(line, "]")
		if end <= 1 {
			return "", "", fmt.Errorf("invalid bracketed IPv6 host")
		}
		host = line[1:end]
		if net.ParseIP(host) == nil {
			return "", "", fmt.Errorf("invalid IPv6 address")
		}
		after := line[end+1:]
		if !strings.HasPrefix(after, ":") || len(after) < 2 {
			return "", "", fmt.Errorf("missing port after IPv6 host")
		}
		return host, after[1:], nil
	}

	idx := strings.Index(line, ":")
	if idx <= 0 {
		return "", "", fmt.Errorf("missing host or port")
	}
	host = line[:idx]
	if !isValidHost(host) {
		return "", "", fmt.Errorf("invalid host %q", host)
	}
	rest = line[idx+1:]
	if rest == "" {
		return "", "", fmt.Errorf("missing port")
	}
	return host, rest, nil
}

func isValidHost(host string) bool {
	if host == "" || strings.ContainsAny(host, " \t\r\n/@") {
		return false
	}
	return true
}

func parsePort(s string) (int, error) {
	if s == "" {
		return 0, fmt.Errorf("missing port")
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("invalid port %q", s)
		}
	}
	port, err := strconv.Atoi(s)
	if err != nil || !model.IsValidPort(port) {
		return 0, fmt.Errorf("port %q out of range (1-65535)", s)
	}
	return port, nil
}
