package clientcfg

import (
	"bytes"
	"encoding/base64"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"homeproxy/internal/model"
)

func TestExportShareLinksAndRealSingBoxCheck(t *testing.T) {
	ssRes, err := Export(model.PortMapping{
		Name:        "US Residential",
		ListenPort:  10001,
		InboundType: model.InboundShadowsocks,
		Credential:  "ss-pass-123",
		Method:      "aes-128-gcm",
	}, "vpn.example.com")
	if err != nil {
		t.Fatalf("Export SS failed: %v", err)
	}

	wantUserInfo := base64.RawURLEncoding.EncodeToString([]byte("aes-128-gcm:ss-pass-123"))
	wantSSPrefix := "ss://" + wantUserInfo + "@vpn.example.com:10001#"
	if !strings.HasPrefix(ssRes.ShareURL, wantSSPrefix) {
		t.Fatalf("unexpected SS share URL: %s (want prefix %s)", ssRes.ShareURL, wantSSPrefix)
	}

	vlessRes, err := Export(model.PortMapping{
		Name:        "UK Node",
		ListenPort:  10002,
		InboundType: model.InboundVLESS,
		Credential:  "11111111-1111-1111-1111-111111111111",
	}, "203.0.113.10")
	if err != nil {
		t.Fatalf("Export VLESS failed: %v", err)
	}

	parsed, err := url.Parse(vlessRes.ShareURL)
	if err != nil {
		t.Fatalf("parse VLESS URL: %v", err)
	}
	if parsed.Scheme != "vless" || parsed.User.Username() != "11111111-1111-1111-1111-111111111111" || parsed.Host != "203.0.113.10:10002" {
		t.Fatalf("unexpected VLESS URL: %s", vlessRes.ShareURL)
	}

	const realBin = "/usr/bin/sing-box"
	if _, err := os.Stat(realBin); err != nil {
		t.Skip("/usr/bin/sing-box not present in test environment")
	}

	tmpDir := t.TempDir()
	for name, data := range map[string][]byte{
		"ss-client.json":    ssRes.SingboxConfig,
		"vless-client.json": vlessRes.SingboxConfig,
	} {
		p := filepath.Join(tmpDir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		cmd := exec.Command(realBin, "check", "-c", p)
		cmd.Stdout = &out
		cmd.Stderr = &out
		if err := cmd.Run(); err != nil {
			t.Fatalf("sing-box check failed for %s: %v (%s)", name, err, out.String())
		}
	}
}

func TestExportValidation(t *testing.T) {
	if _, err := Export(model.PortMapping{ListenPort: 10001, InboundType: model.InboundVLESS, Credential: "uuid"}, ""); err == nil {
		t.Fatal("expected error for empty serverHost")
	}
	if _, err := Export(model.PortMapping{ListenPort: 0, InboundType: model.InboundVLESS, Credential: "uuid"}, "1.2.3.4"); err == nil {
		t.Fatal("expected error for invalid port")
	}
}
