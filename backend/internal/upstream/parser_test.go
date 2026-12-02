package upstream

import (
	"testing"

	"homeproxy/internal/model"
)

func TestParseBatchValidFormats(t *testing.T) {
	input := `
# IPRoyal residential proxies
geo.iproyal.com:12321:user1:pass1
192.168.1.10:8080
http://alice:s3cr3t@proxy.example.com:3128
socks5://bob:pa%20ss@10.0.0.2:1080
socks5://10.0.0.3:1081
[::1]:9050:ipv6user:ipv6pass
host.example.com:8000:u:p:with:colons
`
	res := ParseBatch(input, model.ProtocolHTTP)
	if len(res.Errors) != 0 {
		t.Fatalf("expected 0 errors, got %+v", res.Errors)
	}
	if len(res.Proxies) != 7 {
		t.Fatalf("expected 7 proxies, got %d", len(res.Proxies))
	}

	// 1. host:port:user:pass
	if p := res.Proxies[0]; p.Protocol != "http" || p.Host != "geo.iproyal.com" || p.Port != 12321 || p.Username != "user1" || p.Password != "pass1" {
		t.Fatalf("unexpected proxy[0]: %+v", p)
	}
	// 2. host:port
	if p := res.Proxies[1]; p.Protocol != "http" || p.Host != "192.168.1.10" || p.Port != 8080 || p.Username != "" {
		t.Fatalf("unexpected proxy[1]: %+v", p)
	}
	// 3. http:// URI
	if p := res.Proxies[2]; p.Protocol != "http" || p.Host != "proxy.example.com" || p.Port != 3128 || p.Username != "alice" || p.Password != "s3cr3t" {
		t.Fatalf("unexpected proxy[2]: %+v", p)
	}
	// 4. socks5:// URI with encoded space
	if p := res.Proxies[3]; p.Protocol != "socks5" || p.Host != "10.0.0.2" || p.Port != 1080 || p.Username != "bob" || p.Password != "pa ss" {
		t.Fatalf("unexpected proxy[3]: %+v", p)
	}
	// 5. socks5:// without auth
	if p := res.Proxies[4]; p.Protocol != "socks5" || p.Host != "10.0.0.3" || p.Port != 1081 || p.Username != "" {
		t.Fatalf("unexpected proxy[4]: %+v", p)
	}
	// 6. IPv6 bracketed
	if p := res.Proxies[5]; p.Host != "::1" || p.Port != 9050 || p.Username != "ipv6user" || p.Password != "ipv6pass" {
		t.Fatalf("unexpected proxy[5]: %+v", p)
	}
	// 7. password containing colons
	if p := res.Proxies[6]; p.Host != "host.example.com" || p.Port != 8000 || p.Username != "u" || p.Password != "p:with:colons" {
		t.Fatalf("unexpected proxy[6]: %+v", p)
	}
}

func TestParseBatchDefaultProtocol(t *testing.T) {
	res := ParseBatch("127.0.0.1:1080", model.ProtocolSOCKS5)
	if len(res.Errors) != 0 || len(res.Proxies) != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Proxies[0].Protocol != model.ProtocolSOCKS5 {
		t.Fatalf("expected socks5, got %s", res.Proxies[0].Protocol)
	}
}

func TestParseBatchInvalidFormats(t *testing.T) {
	cases := []struct {
		name  string
		line  string
		proto string
	}{
		{"port zero", "1.2.3.4:0", "http"},
		{"port over 65535", "1.2.3.4:65536", "http"},
		{"non-numeric port", "1.2.3.4:abc", "http"},
		{"missing host", ":8080", "http"},
		{"missing port", "1.2.3.4", "http"},
		{"three colon parts", "1.2.3.4:8080:onlyuser", "http"},
		{"empty password in 4-part", "1.2.3.4:8080:user:", "http"},
		{"empty username in 4-part", "1.2.3.4:8080::pass", "http"},
		{"unsupported uri scheme", "ftp://1.2.3.4:21", "http"},
		{"uri missing port", "http://1.2.3.4", "http"},
		{"uri missing host", "socks5://:1080", "http"},
		{"invalid default protocol", "1.2.3.4:8080", "vmess"},
		{"invalid ipv6", "[not-an-ip]:8080", "http"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := ParseBatch(tc.line, tc.proto)
			if len(res.Proxies) != 0 {
				t.Fatalf("expected 0 proxies for %q, got %+v", tc.line, res.Proxies)
			}
			if len(res.Errors) != 1 {
				t.Fatalf("expected 1 error for %q, got %+v", tc.line, res.Errors)
			}
		})
	}
}
