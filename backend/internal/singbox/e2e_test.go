package singbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"homeproxy/internal/model"
)

func allocFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocFreePort: %v", err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitForSingboxStarted(t *testing.T, name string, runner *Runner, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, line := range runner.Logs() {
			if strings.Contains(line, "sing-box started") {
				return
			}
		}
		if st := runner.Status(); !st.Running {
			t.Fatalf("%s exited prematurely (lastError=%q, logs=%v)", name, st.LastError, runner.Logs())
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s to start (logs=%v)", name, runner.Logs())
}

func startTaggedMockProxy(t *testing.T, tag string, hits *atomic.Int32) (host string, port int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Method == http.MethodConnect {
			dst, err := net.DialTimeout("tcp", r.Host, 2*time.Second)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				_ = dst.Close()
				http.Error(w, "hijack unsupported", http.StatusInternalServerError)
				return
			}
			src, _, err := hj.Hijack()
			if err != nil {
				_ = dst.Close()
				return
			}
			_, _ = src.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
			go func() {
				defer dst.Close()
				defer src.Close()
				_, _ = io.Copy(dst, src)
			}()
			go func() {
				defer dst.Close()
				defer src.Close()
				_, _ = io.Copy(src, dst)
			}()
			return
		}
		w.Header().Set("X-Proxy-Tag", tag)
		_, _ = io.WriteString(w, tag)
	}))
	t.Cleanup(srv.Close)

	h, pStr, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := strconv.Atoi(pStr)
	if err != nil {
		t.Fatal(err)
	}
	return h, p
}

// TestE2EMultiExitIsolation verifies with real /usr/bin/sing-box processes that
// two inbound ports (Shadowsocks and VLESS) route exclusively to their assigned
// upstream proxies without cross-talk.
func TestE2EMultiExitIsolation(t *testing.T) {
	const realBin = "/usr/bin/sing-box"
	if _, err := os.Stat(realBin); err != nil {
		t.Skip("/usr/bin/sing-box not present in test environment")
	}

	var hitsA, hitsB atomic.Int32
	hostA, portA := startTaggedMockProxy(t, "EXIT_A", &hitsA)
	hostB, portB := startTaggedMockProxy(t, "EXIT_B", &hitsB)

	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ECHO_OK")
	}))
	t.Cleanup(echoSrv.Close)

	srvPortA := allocFreePort(t)
	srvPortB := allocFreePort(t)
	cliPortA := allocFreePort(t)
	cliPortB := allocFreePort(t)

	upstreams := map[string]model.UpstreamProxy{
		"up_a": {ID: "up_a", Protocol: model.ProtocolHTTP, Host: hostA, Port: portA},
		"up_b": {ID: "up_b", Protocol: model.ProtocolHTTP, Host: hostB, Port: portB},
	}
	mappings := []model.PortMapping{
		{
			ID:          "map_a",
			ListenPort:  srvPortA,
			InboundType: model.InboundShadowsocks,
			Credential:  "e2e-ss-secret",
			Method:      "aes-128-gcm",
			UpstreamID:  "up_a",
			Enabled:     true,
			BlockQUIC:   true,
		},
		{
			ID:          "map_b",
			ListenPort:  srvPortB,
			InboundType: model.InboundVLESS,
			Credential:  "11111111-1111-1111-1111-111111111111",
			UpstreamID:  "up_b",
			Enabled:     true,
			BlockQUIC:   true,
		},
	}

	tmpDir := t.TempDir()
	srvCfgData, err := GenerateConfig(mappings, upstreams)
	if err != nil {
		t.Fatalf("GenerateConfig: %v", err)
	}
	srvCfgPath := filepath.Join(tmpDir, "server.json")
	if err := WriteAndValidate(context.Background(), realBin, srvCfgPath, srvCfgData); err != nil {
		t.Fatalf("WriteAndValidate server config: %v", err)
	}

	srvRunner := NewRunner(realBin)
	if err := srvRunner.Start(srvCfgPath, 2); err != nil {
		t.Fatalf("start sing-box server: %v", err)
	}
	t.Cleanup(func() { _ = srvRunner.Stop() })

	waitForSingboxStarted(t, "srvRunner", srvRunner, 5*time.Second)

	// Start a real sing-box client instance with two local HTTP inbounds
	// forwarding into srvPortA (SS) and srvPortB (VLESS) respectively.
	clientCfg := map[string]any{
		"log": map[string]any{"level": "info"},
		"inbounds": []map[string]any{
			{"type": "http", "tag": "cli-a", "listen": "127.0.0.1", "listen_port": cliPortA},
			{"type": "http", "tag": "cli-b", "listen": "127.0.0.1", "listen_port": cliPortB},
		},
		"outbounds": []map[string]any{
			{
				"type":        "shadowsocks",
				"tag":         "srv-a",
				"server":      "127.0.0.1",
				"server_port": srvPortA,
				"method":      "aes-128-gcm",
				"password":    "e2e-ss-secret",
			},
			{
				"type":        "vless",
				"tag":         "srv-b",
				"server":      "127.0.0.1",
				"server_port": srvPortB,
				"uuid":        "11111111-1111-1111-1111-111111111111",
			},
		},
		"route": map[string]any{
			"rules": []map[string]any{
				{"inbound": []string{"cli-a"}, "outbound": "srv-a"},
				{"inbound": []string{"cli-b"}, "outbound": "srv-b"},
			},
			"final": "srv-a",
		},
	}
	clientCfgBytes, err := json.MarshalIndent(clientCfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	cliCfgPath := filepath.Join(tmpDir, "client.json")
	if err := WriteAndValidate(context.Background(), realBin, cliCfgPath, clientCfgBytes); err != nil {
		t.Fatalf("WriteAndValidate client config: %v", err)
	}

	cliRunner := NewRunner(realBin)
	if err := cliRunner.Start(cliCfgPath, 2); err != nil {
		t.Fatalf("start sing-box client: %v", err)
	}
	t.Cleanup(func() { _ = cliRunner.Stop() })

	waitForSingboxStarted(t, "cliRunner", cliRunner, 5*time.Second)

	sendViaClient := func(localPort int) string {
		proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", localPort))
		c := &http.Client{
			Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
			Timeout:   5 * time.Second,
		}
		resp, err := c.Get(echoSrv.URL + "/check")
		if err != nil {
			t.Fatalf("GET via client port %d failed: %v (srvLogs=%v, cliLogs=%v)", localPort, err, srvRunner.Logs(), cliRunner.Logs())
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return string(body)
	}

	if got := sendViaClient(cliPortA); got != "ECHO_OK" {
		t.Fatalf("port A expected ECHO_OK, got %q", got)
	}
	if hitsA.Load() != 1 || hitsB.Load() != 0 {
		t.Fatalf("after port A request: hitsA=%d hitsB=%d", hitsA.Load(), hitsB.Load())
	}

	if got := sendViaClient(cliPortB); got != "ECHO_OK" {
		t.Fatalf("port B expected ECHO_OK, got %q", got)
	}
	if hitsA.Load() != 1 || hitsB.Load() != 1 {
		t.Fatalf("after port B request: hitsA=%d hitsB=%d", hitsA.Load(), hitsB.Load())
	}
}

// TestE2EDirectExit verifies with real /usr/bin/sing-box processes that a
// mapping with empty UpstreamID routes traffic directly to the destination
// without any upstream proxy.
func TestE2EDirectExit(t *testing.T) {
	const realBin = "/usr/bin/sing-box"
	if _, err := os.Stat(realBin); err != nil {
		t.Skip("/usr/bin/sing-box not present in test environment")
	}

	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "ECHO_DIRECT_OK")
	}))
	t.Cleanup(echoSrv.Close)

	srvPort := allocFreePort(t)
	cliPort := allocFreePort(t)

	tmpDir := t.TempDir()
	srvCfgData, err := GenerateConfig([]model.PortMapping{
		{
			ID:          "map_direct",
			ListenPort:  srvPort,
			InboundType: model.InboundShadowsocks,
			Credential:  "e2e-direct-secret",
			Method:      "aes-128-gcm",
			UpstreamID:  "",
			Enabled:     true,
			BlockQUIC:   true,
		},
	}, map[string]model.UpstreamProxy{})
	if err != nil {
		t.Fatalf("GenerateConfig direct: %v", err)
	}
	srvCfgPath := filepath.Join(tmpDir, "server-direct.json")
	if err := WriteAndValidate(context.Background(), realBin, srvCfgPath, srvCfgData); err != nil {
		t.Fatalf("WriteAndValidate server direct config: %v", err)
	}

	srvRunner := NewRunner(realBin)
	if err := srvRunner.Start(srvCfgPath, 1); err != nil {
		t.Fatalf("start sing-box server: %v", err)
	}
	t.Cleanup(func() { _ = srvRunner.Stop() })

	waitForSingboxStarted(t, "srvRunner", srvRunner, 5*time.Second)

	clientCfg := map[string]any{
		"log": map[string]any{"level": "info"},
		"inbounds": []map[string]any{
			{"type": "http", "tag": "cli-direct", "listen": "127.0.0.1", "listen_port": cliPort},
		},
		"outbounds": []map[string]any{
			{
				"type":        "shadowsocks",
				"tag":         "srv-direct",
				"server":      "127.0.0.1",
				"server_port": srvPort,
				"method":      "aes-128-gcm",
				"password":    "e2e-direct-secret",
			},
		},
		"route": map[string]any{"final": "srv-direct"},
	}
	clientCfgBytes, err := json.MarshalIndent(clientCfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	cliCfgPath := filepath.Join(tmpDir, "client-direct.json")
	if err := WriteAndValidate(context.Background(), realBin, cliCfgPath, clientCfgBytes); err != nil {
		t.Fatalf("WriteAndValidate client direct config: %v", err)
	}

	cliRunner := NewRunner(realBin)
	if err := cliRunner.Start(cliCfgPath, 1); err != nil {
		t.Fatalf("start sing-box client: %v", err)
	}
	t.Cleanup(func() { _ = cliRunner.Stop() })

	waitForSingboxStarted(t, "cliRunner", cliRunner, 5*time.Second)

	proxyURL, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", cliPort))
	c := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL), DisableKeepAlives: true},
		Timeout:   5 * time.Second,
	}
	resp, err := c.Get(echoSrv.URL + "/direct")
	if err != nil {
		t.Fatalf("GET via direct mapping failed: %v (srvLogs=%v, cliLogs=%v)", err, srvRunner.Logs(), cliRunner.Logs())
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "ECHO_DIRECT_OK" {
		t.Fatalf("expected ECHO_DIRECT_OK, got %q", string(body))
	}
}
