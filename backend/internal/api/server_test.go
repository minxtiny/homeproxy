package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"homeproxy/internal/health"
	"homeproxy/internal/model"
	"homeproxy/internal/singbox"
	"homeproxy/internal/store"
)

type mockController struct {
	reloadCount    int
	lastDelay      time.Duration
	lastConfig     []byte
	activeMappings int
	status         model.ServiceStatus
	logs           []string
}

func (m *mockController) ApplyAndReload(_ context.Context, cfgData []byte, activeMappings int) error {
	if err := m.ValidateAndWrite(context.Background(), cfgData); err != nil {
		return err
	}
	m.ScheduleReload(activeMappings, 0)
	return nil
}

func (m *mockController) ValidateAndWrite(_ context.Context, cfgData []byte) error {
	m.lastConfig = cfgData
	return nil
}

func (m *mockController) ScheduleReload(activeMappings int, delay time.Duration) {
	m.reloadCount++
	m.lastDelay = delay
	m.activeMappings = activeMappings
	m.status = model.ServiceStatus{
		Running:        true,
		PID:            12345,
		ConfigPath:     "/tmp/singbox.json",
		ActiveMappings: activeMappings,
	}
}

func (m *mockController) Status() model.ServiceStatus {
	return m.status
}

func (m *mockController) Logs() []string {
	return m.logs
}

func setupTestServer(t *testing.T, probeURL string) (*Server, *mockController) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctrl := &mockController{
		logs: []string{"sing-box started"},
	}
	prober := health.NewProber(probeURL)
	srv := NewServer(st, prober, ctrl, "secret-admin-token")
	return srv, ctrl
}

func doReq(t *testing.T, handler http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		buf = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, buf)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestAuthMiddlewareAndLogin(t *testing.T) {
	srv, _ := setupTestServer(t, "")
	h := srv.Handler()

	// Unauthenticated requests must return 401.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/upstreams"},
		{http.MethodPost, "/api/mappings"},
		{http.MethodGet, "/api/service/status"},
	} {
		rec := doReq(t, h, tc.method, tc.path, "", nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token: expected 401, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Wrong Bearer token must return 401.
	rec := doReq(t, h, http.MethodGet, "/api/upstreams", "wrong-token", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong token: expected 401, got %d", rec.Code)
	}

	// Login with invalid token -> 401.
	rec = doReq(t, h, http.MethodPost, "/api/auth/login", "", map[string]string{"token": "nope"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("login bad token: expected 401, got %d", rec.Code)
	}

	// Login with valid token -> 200 + cookie.
	rec = doReq(t, h, http.MethodPost, "/api/auth/login", "", map[string]string{"token": "secret-admin-token"})
	if rec.Code != http.StatusOK {
		t.Fatalf("login valid token: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != authCookieName {
		t.Fatalf("expected %s cookie, got %+v", authCookieName, cookies)
	}

	// Cookie-authenticated request -> 200.
	req := httptest.NewRequest(http.MethodGet, "/api/service/status", nil)
	req.AddCookie(cookies[0])
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusOK {
		t.Fatalf("cookie auth: expected 200, got %d", rec2.Code)
	}
}

func TestUpstreamsBatchAndHealthCheckAPI(t *testing.T) {
	echoSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ip":"198.51.100.99"}`))
	}))
	defer echoSrv.Close()

	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(r.RequestURI)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer proxySrv.Close()

	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(proxySrv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)

	srv, _ := setupTestServer(t, echoSrv.URL)
	h := srv.Handler()
	const tok = "secret-admin-token"

	// Batch import 1 valid (with password) + 1 invalid line.
	rec := doReq(t, h, http.MethodPost, "/api/upstreams/batch", tok, map[string]string{
		"text": host + ":" + strconv.Itoa(port) + ":myuser:secret_pass_xyz\nbad_line_without_port",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("batch import: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "secret_pass_xyz") {
		t.Fatalf("API response leaked password: %s", rec.Body.String())
	}

	var batchResp struct {
		Created []upstreamDTO `json:"created"`
		Errors  []any         `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &batchResp); err != nil {
		t.Fatal(err)
	}
	if len(batchResp.Created) != 1 || len(batchResp.Errors) != 1 || !batchResp.Created[0].HasPassword {
		t.Fatalf("unexpected batch response: %+v", batchResp)
	}

	upID := batchResp.Created[0].ID

	// Health check endpoint.
	rec = doReq(t, h, http.MethodPost, "/api/upstreams/"+upID+"/check", tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("check upstream: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	var checkResp struct {
		Upstream upstreamDTO        `json:"upstream"`
		Probe    health.ProbeResult `json:"probe"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &checkResp); err != nil {
		t.Fatal(err)
	}
	if !checkResp.Probe.Healthy || checkResp.Probe.ExitIP != "198.51.100.99" || checkResp.Upstream.Status != model.UpstreamStatusHealthy {
		t.Fatalf("unexpected check response: %+v", checkResp)
	}
}

func TestMappingsCRUDAndServiceReloadAPI(t *testing.T) {
	srv, ctrl := setupTestServer(t, "")
	h := srv.Handler()
	const tok = "secret-admin-token"

	// Create upstream first.
	rec := doReq(t, h, http.MethodPost, "/api/upstreams", tok, map[string]any{
		"protocol": "http",
		"host":     "127.0.0.1",
		"port":     8080,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create upstream: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	var up upstreamDTO
	_ = json.Unmarshal(rec.Body.Bytes(), &up)

	// Create mapping -> triggers sing-box reload.
	rec = doReq(t, h, http.MethodPost, "/api/mappings", tok, map[string]any{
		"listen_port":  10001,
		"inbound_type": "shadowsocks",
		"credential":   "pw123",
		"upstream_id":  up.ID,
		"enabled":      true,
		"block_quic":   true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create mapping: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	var m model.PortMapping
	_ = json.Unmarshal(rec.Body.Bytes(), &m)
	if ctrl.reloadCount != 1 || ctrl.activeMappings != 1 {
		t.Fatalf("expected 1 reload and 1 active mapping, got reloads=%d active=%d", ctrl.reloadCount, ctrl.activeMappings)
	}

	// Duplicate listen_port -> 409 Conflict.
	rec = doReq(t, h, http.MethodPost, "/api/mappings", tok, map[string]any{
		"listen_port":  10001,
		"inbound_type": "vless",
		"credential":   "11111111-1111-1111-1111-111111111111",
		"upstream_id":  up.ID,
		"enabled":      true,
	})
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate port: expected 409, got %d", rec.Code)
	}

	// Deleting referenced upstream -> 409 Conflict.
	rec = doReq(t, h, http.MethodDelete, "/api/upstreams/"+up.ID, tok, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("delete in-use upstream: expected 409, got %d", rec.Code)
	}

	// Update mapping -> triggers reload.
	rec = doReq(t, h, http.MethodPut, "/api/mappings/"+m.ID, tok, map[string]any{
		"listen_port":  10002,
		"inbound_type": "vless",
		"credential":   "11111111-1111-1111-1111-111111111111",
		"upstream_id":  up.ID,
		"enabled":      true,
		"block_quic":   false,
	})
	if rec.Code != http.StatusOK || ctrl.reloadCount != 2 {
		t.Fatalf("update mapping: code=%d reloads=%d body=%s", rec.Code, ctrl.reloadCount, rec.Body.String())
	}

	// Export client config (unauthenticated -> 401; authenticated -> 200 with vless:// and TUN JSON).
	rec = doReq(t, h, http.MethodGet, "/api/mappings/"+m.ID+"/client-config", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("client-config without auth: expected 401, got %d", rec.Code)
	}
	srv.SetServerHost("vpn.test.local")
	rec = doReq(t, h, http.MethodGet, "/api/mappings/"+m.ID+"/client-config", tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("client-config: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "vless://11111111-1111-1111-1111-111111111111@vpn.test.local:10002") || !strings.Contains(rec.Body.String(), `"tun-in"`) {
		t.Fatalf("unexpected client-config body: %s", rec.Body.String())
	}

	// Manual reload endpoint.
	rec = doReq(t, h, http.MethodPost, "/api/service/reload", tok, nil)
	if rec.Code != http.StatusOK || ctrl.reloadCount != 3 {
		t.Fatalf("manual reload: code=%d reloads=%d", rec.Code, ctrl.reloadCount)
	}

	// Delete mapping -> triggers reload, then delete upstream succeeds.
	rec = doReq(t, h, http.MethodDelete, "/api/mappings/"+m.ID, tok, nil)
	if rec.Code != http.StatusOK || ctrl.reloadCount != 4 || ctrl.activeMappings != 0 {
		t.Fatalf("delete mapping: code=%d reloads=%d active=%d", rec.Code, ctrl.reloadCount, ctrl.activeMappings)
	}
	rec = doReq(t, h, http.MethodDelete, "/api/upstreams/"+up.ID, tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete unused upstream: expected 200, got %d", rec.Code)
	}
}

func TestStaticDirHostingAndSPAFallback(t *testing.T) {
	srv, _ := setupTestServer(t, "")
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("<html>SPA_INDEX</html>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(staticDir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staticDir, "assets", "app.js"), []byte("console.log('ok');"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv.SetStaticDir(staticDir)
	h := srv.Handler()

	// 1. Root serves index.html.
	rec := doReq(t, h, http.MethodGet, "/", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SPA_INDEX") {
		t.Fatalf("GET /: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Static asset serves exact file.
	rec = doReq(t, h, http.MethodGet, "/assets/app.js", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "console.log('ok')") {
		t.Fatalf("GET /assets/app.js: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Unknown client route falls back to index.html.
	rec = doReq(t, h, http.MethodGet, "/mappings", "", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "SPA_INDEX") {
		t.Fatalf("GET /mappings SPA fallback: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. /api/* routes are NOT intercepted by SPA fallback.
	rec = doReq(t, h, http.MethodGet, "/api/upstreams", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/upstreams without auth: expected 401, got %d", rec.Code)
	}
	rec = doReq(t, h, http.MethodGet, "/api/nonexistent", "", nil)
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "SPA_INDEX") {
		t.Fatalf("GET /api/nonexistent: expected 404 without SPA fallback, got code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestDirectMappingZeroUpstreamsAndExportAPI(t *testing.T) {
	srv, ctrl := setupTestServer(t, "")
	srv.SetServerHost("direct.test.local")
	h := srv.Handler()
	const tok = "secret-admin-token"

	// Create a direct mapping with 0 upstreams in database.
	rec := doReq(t, h, http.MethodPost, "/api/mappings", tok, map[string]any{
		"name":         "direct-node",
		"listen_port":  10088,
		"inbound_type": "shadowsocks",
		"credential":   "direct-secret",
		"method":       "aes-128-gcm",
		"upstream_id":  "",
		"enabled":      true,
		"block_quic":   true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create direct mapping: expected 201, got %d (%s)", rec.Code, rec.Body.String())
	}
	if ctrl.reloadCount != 1 || ctrl.activeMappings != 1 {
		t.Fatalf("expected reloadCount=1 activeMappings=1, got %d / %d", ctrl.reloadCount, ctrl.activeMappings)
	}
	if !strings.Contains(string(ctrl.lastConfig), `"outbound": "direct"`) {
		t.Fatalf("expected generated sing-box config to route to direct, got: %s", string(ctrl.lastConfig))
	}

	var m model.PortMapping
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if m.UpstreamID != "" {
		t.Fatalf("expected empty upstream_id, got %q", m.UpstreamID)
	}

	// Export client config for direct mapping succeeds.
	rec = doReq(t, h, http.MethodGet, "/api/mappings/"+m.ID+"/client-config", tok, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("export direct client-config: expected 200, got %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "ss://") || !strings.Contains(rec.Body.String(), "direct.test.local") {
		t.Fatalf("unexpected direct client-config response: %s", rec.Body.String())
	}
	if ctrl.lastDelay != reloadDelay {
		t.Fatalf("expected async reload delay %v, got %v", reloadDelay, ctrl.lastDelay)
	}
}

func TestSingboxControllerScheduleReloadDebounceAndClose(t *testing.T) {
	tmpDir := t.TempDir()
	mockBin := filepath.Join(tmpDir, "mock-sing-box.sh")
	countFile := filepath.Join(tmpDir, "reloads.count")
	script := `#!/bin/sh
if [ "$1" = "check" ]; then
  exit 0
fi
if [ "$1" = "run" ]; then
  echo "run" >> "` + countFile + `"
  trap 'exit 0' TERM INT
  while true; do sleep 1; done
fi
`
	if err := os.WriteFile(mockBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(tmpDir, "singbox.json")
	runner := singbox.NewRunner(mockBin)
	t.Cleanup(func() { _ = runner.Stop() })

	ctrl := &SingboxController{
		BinPath:    mockBin,
		ConfigPath: cfgPath,
		Runner:     runner,
	}
	if err := ctrl.ValidateAndWrite(context.Background(), []byte(`{"ok":true}`)); err != nil {
		t.Fatalf("ValidateAndWrite failed: %v", err)
	}

	// Burst of 3 rapid ScheduleReload calls should coalesce into 1 reload with activeMappings=5.
	ctrl.ScheduleReload(1, 40*time.Millisecond)
	ctrl.ScheduleReload(2, 40*time.Millisecond)
	ctrl.ScheduleReload(5, 40*time.Millisecond)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st := ctrl.Status()
		if st.Running && st.ActiveMappings == 5 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	st := ctrl.Status()
	if !st.Running || st.ActiveMappings != 5 {
		t.Fatalf("expected debounced reload with ActiveMappings=5, got %+v", st)
	}

	// Allow any stray execution window to pass, then verify only 1 reload ran.
	time.Sleep(80 * time.Millisecond)
	rawCount, err := os.ReadFile(countFile)
	if err != nil {
		t.Fatalf("read count file: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(rawCount)), "\n")
	if len(lines) != 1 {
		t.Fatalf("expected exactly 1 coalesced reload, got %d (%q)", len(lines), string(rawCount))
	}

	// Scheduling after Close or cancelling before delay must not run.
	ctrl.ScheduleReload(9, 60*time.Millisecond)
	ctrl.Close()
	time.Sleep(100 * time.Millisecond)
	if ctrl.Status().ActiveMappings != 5 {
		t.Fatalf("expected Close to cancel pending reload, got %+v", ctrl.Status())
	}
}
