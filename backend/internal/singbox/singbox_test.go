package singbox

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"homeproxy/internal/model"
)

func TestGenerateConfigMultiPortAndBlockQUIC(t *testing.T) {
	upstreams := map[string]model.UpstreamProxy{
		"up_1": {
			ID:       "up_1",
			Protocol: model.ProtocolHTTP,
			Host:     "proxy-a.example.com",
			Port:     8080,
			Username: "u1",
			Password: "p1",
		},
		"up_2": {
			ID:       "up_2",
			Protocol: model.ProtocolSOCKS5,
			Host:     "proxy-b.example.com",
			Port:     1080,
			Username: "u2",
			Password: "p2",
		},
	}

	mappings := []model.PortMapping{
		{
			ID:          "map_1",
			ListenPort:  10001,
			InboundType: model.InboundShadowsocks,
			Credential:  "ss-secret",
			Method:      "aes-128-gcm",
			UpstreamID:  "up_1",
			Enabled:     true,
			BlockQUIC:   true,
		},
		{
			ID:          "map_2",
			ListenPort:  10002,
			InboundType: model.InboundVLESS,
			Credential:  "11111111-1111-1111-1111-111111111111",
			UpstreamID:  "up_2",
			Enabled:     true,
			BlockQUIC:   false,
		},
		{
			ID:          "map_3",
			ListenPort:  10003,
			InboundType: model.InboundShadowsocks,
			Credential:  "disabled-secret",
			UpstreamID:  "up_1",
			Enabled:     false,
			BlockQUIC:   true,
		},
	}

	raw, err := GenerateConfig(mappings, upstreams)
	if err != nil {
		t.Fatalf("GenerateConfig failed: %v", err)
	}

	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal generated config: %v", err)
	}

	if len(cfg.Inbounds) != 2 {
		t.Fatalf("expected 2 enabled inbounds, got %d", len(cfg.Inbounds))
	}
	if cfg.Inbounds[0].Tag != "in-10001" || cfg.Inbounds[1].Tag != "in-10002" {
		t.Fatalf("unexpected inbound tags: %+v", cfg.Inbounds)
	}

	// Expect 2 upstream outbounds + 1 direct outbound.
	if len(cfg.Outbounds) != 3 {
		t.Fatalf("expected 3 outbounds, got %d", len(cfg.Outbounds))
	}
	if cfg.Outbounds[0].Type != "http" || cfg.Outbounds[1].Type != "socks" || cfg.Outbounds[1].Version != "5" {
		t.Fatalf("unexpected outbounds: %+v", cfg.Outbounds)
	}

	// Verify QUIC reject rule exists for in-10001 but NOT for in-10002.
	var quic10001, quic10002 bool
	var route10001, route10002 string
	for _, r := range cfg.Route.Rules {
		if len(r.Inbound) == 1 && r.Inbound[0] == "in-10001" {
			if r.Protocol == "quic" && r.Action == "reject" {
				quic10001 = true
			}
			if r.Outbound != "" {
				route10001 = r.Outbound
			}
		}
		if len(r.Inbound) == 1 && r.Inbound[0] == "in-10002" {
			if r.Protocol == "quic" && r.Action == "reject" {
				quic10002 = true
			}
			if r.Outbound != "" {
				route10002 = r.Outbound
			}
		}
	}

	if !quic10001 || quic10002 {
		t.Fatalf("unexpected QUIC block state: in-10001=%v in-10002=%v", quic10001, quic10002)
	}
	if route10001 != "out-up_1" || route10002 != "out-up_2" {
		t.Fatalf("unexpected routing isolation: in-10001->%s in-10002->%s", route10001, route10002)
	}
}

func TestGenerateConfigErrors(t *testing.T) {
	_, err := GenerateConfig([]model.PortMapping{
		{ID: "m1", ListenPort: 10001, InboundType: model.InboundVLESS, Credential: "uuid", UpstreamID: "missing", Enabled: true},
	}, map[string]model.UpstreamProxy{})
	if err == nil || !strings.Contains(err.Error(), "missing upstream") {
		t.Fatalf("expected missing upstream error, got %v", err)
	}
}

func TestGenerateConfigDirectExit(t *testing.T) {
	raw, err := GenerateConfig([]model.PortMapping{
		{
			ID:          "m-direct",
			ListenPort:  10099,
			InboundType: model.InboundShadowsocks,
			Credential:  "direct-pass",
			Method:      "aes-128-gcm",
			UpstreamID:  "",
			Enabled:     true,
			BlockQUIC:   true,
		},
	}, map[string]model.UpstreamProxy{})
	if err != nil {
		t.Fatalf("GenerateConfig direct failed: %v", err)
	}

	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("unmarshal direct config: %v", err)
	}
	if len(cfg.Inbounds) != 1 || cfg.Inbounds[0].Tag != "in-10099" {
		t.Fatalf("unexpected inbounds: %+v", cfg.Inbounds)
	}
	if len(cfg.Outbounds) != 1 || cfg.Outbounds[0].Tag != "direct" {
		t.Fatalf("expected only direct outbound, got %+v", cfg.Outbounds)
	}

	var sawQUICReject, sawDirectRoute bool
	for _, r := range cfg.Route.Rules {
		if len(r.Inbound) == 1 && r.Inbound[0] == "in-10099" {
			if r.Protocol == "quic" && r.Action == "reject" {
				sawQUICReject = true
			}
			if r.Outbound == "direct" {
				sawDirectRoute = true
			}
		}
	}
	if !sawQUICReject || !sawDirectRoute {
		t.Fatalf("expected QUIC reject and direct route, got rules=%+v", cfg.Route.Rules)
	}

	const realBin = "/usr/bin/sing-box"
	if _, err := os.Stat(realBin); err == nil {
		cfgPath := filepath.Join(t.TempDir(), "direct.json")
		if err := WriteAndValidate(context.Background(), realBin, cfgPath, raw); err != nil {
			t.Fatalf("real sing-box check for direct config failed: %v", err)
		}
	}
}

func TestWriteAndValidateAtomicAndCheck(t *testing.T) {
	tmpDir := t.TempDir()
	cfgPath := filepath.Join(tmpDir, "singbox.json")
	if err := os.WriteFile(cfgPath, []byte(`{"existing":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Mock sing-box binary that fails check when input contains "INVALID".
	mockBin := filepath.Join(tmpDir, "mock-sing-box.sh")
	script := `#!/bin/sh
if [ "$1" = "check" ] && [ "$2" = "-c" ]; then
  if grep -q "INVALID" "$3"; then
    echo "mock check error: invalid config" >&2
    exit 1
  fi
  exit 0
fi
exit 1
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	// Failing check must NOT overwrite existing config.
	err := WriteAndValidate(context.Background(), mockBin, cfgPath, []byte(`{"INVALID":true}`))
	if err == nil || !strings.Contains(err.Error(), "sing-box check failed") {
		t.Fatalf("expected sing-box check failure, got %v", err)
	}
	got, _ := os.ReadFile(cfgPath)
	if string(got) != `{"existing":true}` {
		t.Fatalf("existing config was modified on failed check: %s", string(got))
	}

	// Passing check must atomically replace config.
	if err := WriteAndValidate(context.Background(), mockBin, cfgPath, []byte(`{"valid":true}`)); err != nil {
		t.Fatalf("WriteAndValidate valid failed: %v", err)
	}
	got, _ = os.ReadFile(cfgPath)
	if string(got) != `{"valid":true}` {
		t.Fatalf("unexpected config content: %s", string(got))
	}
}

func TestWriteAndValidateRealSingBox(t *testing.T) {
	const realBin = "/usr/bin/sing-box"
	if _, err := os.Stat(realBin); err != nil {
		t.Skip("/usr/bin/sing-box not present in test environment")
	}

	upstreams := map[string]model.UpstreamProxy{
		"up_1": {ID: "up_1", Protocol: model.ProtocolHTTP, Host: "127.0.0.1", Port: 8080, Username: "u", Password: "p"},
		"up_2": {ID: "up_2", Protocol: model.ProtocolSOCKS5, Host: "127.0.0.1", Port: 1080},
	}
	mappings := []model.PortMapping{
		{ID: "m1", ListenPort: 20001, InboundType: model.InboundShadowsocks, Credential: "pass1", UpstreamID: "up_1", Enabled: true, BlockQUIC: true},
		{ID: "m2", ListenPort: 20002, InboundType: model.InboundVLESS, Credential: "11111111-1111-1111-1111-111111111111", UpstreamID: "up_2", Enabled: true, BlockQUIC: false},
	}

	data, err := GenerateConfig(mappings, upstreams)
	if err != nil {
		t.Fatalf("GenerateConfig: %v", err)
	}

	cfgPath := filepath.Join(t.TempDir(), "singbox.json")
	if err := WriteAndValidate(context.Background(), realBin, cfgPath, data); err != nil {
		t.Fatalf("real sing-box check failed: %v", err)
	}
}

func TestLogBufferRing(t *testing.T) {
	buf := NewLogBuffer(3)
	buf.Append("l1")
	buf.Append("l2")
	buf.Append("l3")
	buf.Append("l4")
	buf.Append("l5")

	got := buf.Lines()
	want := []string{"l3", "l4", "l5"}
	if len(got) != len(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("index %d: expected %q, got %q", i, want[i], got[i])
		}
	}
}

func TestRunnerStartReloadStopAndCrash(t *testing.T) {
	tmpDir := t.TempDir()
	mockBin := filepath.Join(tmpDir, "mock-sing-box.sh")
	script := `#!/bin/sh
if [ "$1" = "run" ]; then
  echo "starting with $3"
  if grep -q "CRASH" "$3"; then
    echo "fatal crash" >&2
    exit 2
  fi
  trap 'exit 0' TERM INT
  while true; do
    sleep 1
  done
fi
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg1 := filepath.Join(tmpDir, "cfg1.json")
	cfg2 := filepath.Join(tmpDir, "cfg2.json")
	cfgCrash := filepath.Join(tmpDir, "crash.json")
	_ = os.WriteFile(cfg1, []byte(`{"ok":1}`), 0o600)
	_ = os.WriteFile(cfg2, []byte(`{"ok":2}`), 0o600)
	_ = os.WriteFile(cfgCrash, []byte(`{"CRASH":true}`), 0o600)

	runner := NewRunner(mockBin)
	if err := runner.Start(cfg1, 2); err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	st := runner.Status()
	if !st.Running || st.PID == 0 || st.ActiveMappings != 2 || st.ConfigPath != cfg1 {
		t.Fatalf("unexpected status after Start: %+v", st)
	}
	firstPID := st.PID

	if err := runner.Reload(cfg2, 3); err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	st = runner.Status()
	if !st.Running || st.PID == 0 || st.PID == firstPID || st.ActiveMappings != 3 || st.ConfigPath != cfg2 {
		t.Fatalf("unexpected status after Reload: %+v", st)
	}

	if err := runner.Stop(); err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	st = runner.Status()
	if st.Running || st.PID != 0 || st.LastError != "" {
		t.Fatalf("unexpected status after Stop: %+v", st)
	}

	// Verify unexpected exit records LastError.
	if err := runner.Start(cfgCrash, 1); err != nil {
		t.Fatalf("Start crash config failed: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		st = runner.Status()
		if !st.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.Running || st.LastError == "" {
		t.Fatalf("expected crashed process with LastError, got %+v", st)
	}
	if len(runner.Logs()) == 0 {
		t.Fatal("expected captured log lines")
	}
}
