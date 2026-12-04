package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"homeproxy/internal/clientcfg"
	"homeproxy/internal/health"
	"homeproxy/internal/model"
	"homeproxy/internal/singbox"
	"homeproxy/internal/store"
	"homeproxy/internal/upstream"
)

const (
	authCookieName = "homeproxy_token"
	reloadDelay    = 150 * time.Millisecond
)

// ServiceController applies generated sing-box configs and manages the runtime process.
type ServiceController interface {
	ApplyAndReload(ctx context.Context, cfgData []byte, activeMappings int) error
	ValidateAndWrite(ctx context.Context, cfgData []byte) error
	ScheduleReload(activeMappings int, delay time.Duration)
	Status() model.ServiceStatus
	Logs() []string
}

// SingboxController implements ServiceController using WriteAndValidate and Runner.
type SingboxController struct {
	BinPath    string
	ConfigPath string
	Runner     *singbox.Runner

	writeMu   sync.Mutex
	reloadMu  sync.Mutex
	execMu    sync.Mutex
	timer     *time.Timer
	gen       uint64
	pending   int
	closed    bool
}

// ApplyAndReload validates cfgData with sing-box check, writes it atomically, and reloads the runner synchronously.
func (c *SingboxController) ApplyAndReload(ctx context.Context, cfgData []byte, activeMappings int) error {
	if err := c.ValidateAndWrite(ctx, cfgData); err != nil {
		return err
	}
	c.execMu.Lock()
	defer c.execMu.Unlock()
	return c.Runner.Reload(c.ConfigPath, activeMappings)
}

// ValidateAndWrite validates cfgData with sing-box check and atomically writes it to ConfigPath.
func (c *SingboxController) ValidateAndWrite(ctx context.Context, cfgData []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return singbox.WriteAndValidate(ctx, c.BinPath, c.ConfigPath, cfgData)
}

// ScheduleReload debounces and serializes asynchronous sing-box process reloads.
func (c *SingboxController) ScheduleReload(activeMappings int, delay time.Duration) {
	c.reloadMu.Lock()
	defer c.reloadMu.Unlock()
	if c.closed {
		return
	}
	c.gen++
	myGen := c.gen
	c.pending = activeMappings
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(delay, func() {
		c.reloadMu.Lock()
		if c.closed || c.gen != myGen {
			c.reloadMu.Unlock()
			return
		}
		mappings := c.pending
		c.timer = nil
		c.reloadMu.Unlock()

		c.execMu.Lock()
		defer c.execMu.Unlock()
		c.reloadMu.Lock()
		closed := c.closed
		c.reloadMu.Unlock()
		if closed {
			return
		}
		_ = c.Runner.Reload(c.ConfigPath, mappings)
	})
}

// Close cancels any pending scheduled reload and waits for an in-flight reload to finish.
func (c *SingboxController) Close() {
	c.reloadMu.Lock()
	c.closed = true
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	c.reloadMu.Unlock()

	c.execMu.Lock()
	c.execMu.Unlock()
}

// Status returns the current sing-box service status.
func (c *SingboxController) Status() model.ServiceStatus {
	return c.Runner.Status()
}

// Logs returns recent sing-box log lines.
func (c *SingboxController) Logs() []string {
	return c.Runner.Logs()
}

// Server exposes the HomeProxy control-plane REST API and optional SPA static assets.
type Server struct {
	store      *store.Store
	prober     *health.Prober
	controller ServiceController
	adminToken string
	serverHost string
	staticDir  string
	mux        *http.ServeMux
}

// NewServer constructs an API Server with authentication and all REST endpoints registered.
func NewServer(st *store.Store, prober *health.Prober, controller ServiceController, adminToken string) *Server {
	s := &Server{
		store:      st,
		prober:     prober,
		controller: controller,
		adminToken: adminToken,
		mux:        http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

// SetServerHost configures the public hostname/IP used in exported client configs.
func (s *Server) SetServerHost(host string) {
	s.serverHost = strings.TrimSpace(host)
}

// SetStaticDir configures an optional directory of compiled frontend assets
// served with SPA index.html fallback for non-API routes.
func (s *Server) SetStaticDir(dir string) {
	s.staticDir = strings.TrimSpace(dir)
}

// Handler returns the root http.Handler for the API server.
func (s *Server) Handler() http.Handler {
	if s.staticDir == "" {
		return s.mux
	}
	fileServer := http.FileServer(http.Dir(s.staticDir))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api" {
			s.mux.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			s.mux.ServeHTTP(w, r)
			return
		}

		cleanPath := filepath.Clean("/" + r.URL.Path)
		target := filepath.Join(s.staticDir, filepath.FromSlash(strings.TrimPrefix(cleanPath, "/")))
		if info, err := os.Stat(target); err == nil && !info.IsDir() {
			fileServer.ServeHTTP(w, r)
			return
		}

		indexPath := filepath.Join(s.staticDir, "index.html")
		if _, err := os.Stat(indexPath); err == nil {
			http.ServeFile(w, r, indexPath)
			return
		}
		s.mux.ServeHTTP(w, r)
	})
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)

	s.mux.Handle("GET /api/upstreams", s.requireAuth(http.HandlerFunc(s.handleListUpstreams)))
	s.mux.Handle("POST /api/upstreams", s.requireAuth(http.HandlerFunc(s.handleCreateUpstream)))
	s.mux.Handle("POST /api/upstreams/batch", s.requireAuth(http.HandlerFunc(s.handleBatchUpstreams)))
	s.mux.Handle("POST /api/upstreams/{id}/check", s.requireAuth(http.HandlerFunc(s.handleCheckUpstream)))
	s.mux.Handle("DELETE /api/upstreams/{id}", s.requireAuth(http.HandlerFunc(s.handleDeleteUpstream)))

	s.mux.Handle("GET /api/mappings", s.requireAuth(http.HandlerFunc(s.handleListMappings)))
	s.mux.Handle("POST /api/mappings", s.requireAuth(http.HandlerFunc(s.handleCreateMapping)))
	s.mux.Handle("PUT /api/mappings/{id}", s.requireAuth(http.HandlerFunc(s.handleUpdateMapping)))
	s.mux.Handle("DELETE /api/mappings/{id}", s.requireAuth(http.HandlerFunc(s.handleDeleteMapping)))
	s.mux.Handle("GET /api/mappings/{id}/client-config", s.requireAuth(http.HandlerFunc(s.handleClientConfig)))

	s.mux.Handle("GET /api/service/status", s.requireAuth(http.HandlerFunc(s.handleServiceStatus)))
	s.mux.Handle("POST /api/service/reload", s.requireAuth(http.HandlerFunc(s.handleServiceReload)))
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := extractToken(r)
		if !s.isValidToken(token) {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isValidToken(candidate string) bool {
	if s.adminToken == "" || candidate == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(candidate), []byte(s.adminToken)) == 1
}

func extractToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
	}
	if cookie, err := r.Cookie(authCookieName); err == nil {
		return strings.TrimSpace(cookie.Value)
	}
	return ""
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if !s.isValidToken(req.Token) {
		writeError(w, http.StatusUnauthorized, "invalid admin token")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    req.Token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

type upstreamDTO struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Protocol      string `json:"protocol"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	Username      string `json:"username,omitempty"`
	HasPassword   bool   `json:"has_password"`
	Status        string `json:"status"`
	ExitIP        string `json:"exit_ip,omitempty"`
	LatencyMs     int64  `json:"latency_ms,omitempty"`
	LastCheckedAt int64  `json:"last_checked_at,omitempty"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

func toUpstreamDTO(u model.UpstreamProxy) upstreamDTO {
	return upstreamDTO{
		ID:            u.ID,
		Name:          u.Name,
		Protocol:      u.Protocol,
		Host:          u.Host,
		Port:          u.Port,
		Username:      u.Username,
		HasPassword:   u.Password != "",
		Status:        u.Status,
		ExitIP:        u.ExitIP,
		LatencyMs:     u.LatencyMs,
		LastCheckedAt: u.LastCheckedAt,
		CreatedAt:     u.CreatedAt,
		UpdatedAt:     u.UpdatedAt,
	}
}

func (s *Server) handleListUpstreams(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListUpstreams(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	dtos := make([]upstreamDTO, len(items))
	for i, item := range items {
		dtos[i] = toUpstreamDTO(item)
	}
	writeJSON(w, http.StatusOK, dtos)
}

func (s *Server) handleCreateUpstream(w http.ResponseWriter, r *http.Request) {
	var u model.UpstreamProxy
	if err := decodeJSON(r, &u); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateUpstream(r.Context(), &u); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toUpstreamDTO(u))
}

func (s *Server) handleBatchUpstreams(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Text            string `json:"text"`
		DefaultProtocol string `json:"default_protocol"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	parsed := upstream.ParseBatch(req.Text, req.DefaultProtocol)
	var created []model.UpstreamProxy
	if len(parsed.Proxies) > 0 {
		var err error
		created, err = s.store.BatchCreateUpstreams(r.Context(), parsed.Proxies)
		if err != nil {
			writeStoreError(w, err)
			return
		}
	}
	dtos := make([]upstreamDTO, len(created))
	for i, item := range created {
		dtos[i] = toUpstreamDTO(item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"created": dtos,
		"errors":  parsed.Errors,
	})
}

func (s *Server) handleCheckUpstream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	u, err := s.store.GetUpstream(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	res := s.prober.Check(r.Context(), *u)
	status := model.UpstreamStatusUnhealthy
	if res.Healthy {
		status = model.UpstreamStatusHealthy
	}

	if err := s.store.UpdateUpstreamHealth(r.Context(), id, status, res.ExitIP, res.LatencyMs, res.CheckedAt); err != nil {
		writeStoreError(w, err)
		return
	}
	updated, err := s.store.GetUpstream(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"upstream": toUpstreamDTO(*updated),
		"probe":    res,
	})
}

func (s *Server) handleDeleteUpstream(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteUpstream(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListMappings(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListMappings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if items == nil {
		items = []model.PortMapping{}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateMapping(w http.ResponseWriter, r *http.Request) {
	var m model.PortMapping
	if err := decodeJSON(r, &m); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.CreateMapping(r.Context(), &m); err != nil {
		writeStoreError(w, err)
		return
	}
	activeCount, err := s.validateAndWriteSingbox(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("mapping saved but sing-box config check failed: %v", err))
		return
	}
	writeJSON(w, http.StatusCreated, m)
	flushResponse(w)
	if s.controller != nil {
		s.controller.ScheduleReload(activeCount, reloadDelay)
	}
}

func (s *Server) handleUpdateMapping(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	existing, err := s.store.GetMapping(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	var m model.PortMapping
	if err := decodeJSON(r, &m); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	m.ID = id
	m.CreatedAt = existing.CreatedAt
	if m.Name == "" {
		m.Name = existing.Name
	}

	if err := s.store.UpdateMapping(r.Context(), &m); err != nil {
		writeStoreError(w, err)
		return
	}
	activeCount, err := s.validateAndWriteSingbox(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("mapping updated but sing-box config check failed: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, m)
	flushResponse(w)
	if s.controller != nil {
		s.controller.ScheduleReload(activeCount, reloadDelay)
	}
}

func (s *Server) handleDeleteMapping(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteMapping(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	activeCount, err := s.validateAndWriteSingbox(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("mapping deleted but sing-box config check failed: %v", err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	flushResponse(w)
	if s.controller != nil {
		s.controller.ScheduleReload(activeCount, reloadDelay)
	}
}

func (s *Server) handleClientConfig(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	m, err := s.store.GetMapping(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}

	host := s.resolveServerHost(r)
	exported, err := clientcfg.Export(*m, host)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, exported)
}

func (s *Server) resolveServerHost(r *http.Request) string {
	if s.serverHost != "" {
		return s.serverHost
	}
	raw := strings.TrimSpace(r.Host)
	if raw == "" {
		return "127.0.0.1"
	}
	if h, _, err := net.SplitHostPort(raw); err == nil && h != "" {
		return h
	}
	return strings.Trim(raw, "[]")
}

func (s *Server) handleServiceStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": s.controller.Status(),
		"logs":   s.controller.Logs(),
	})
}

func (s *Server) handleServiceReload(w http.ResponseWriter, r *http.Request) {
	activeCount, err := s.validateAndWriteSingbox(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": s.controller.Status(),
		"logs":   s.controller.Logs(),
	})
	flushResponse(w)
	if s.controller != nil {
		s.controller.ScheduleReload(activeCount, reloadDelay)
	}
}

func (s *Server) validateAndWriteSingbox(ctx context.Context) (int, error) {
	if s.controller == nil {
		return 0, nil
	}
	mappings, err := s.store.ListEnabledMappings(ctx)
	if err != nil {
		return 0, fmt.Errorf("list enabled mappings: %w", err)
	}
	upstreams, err := s.store.ListUpstreams(ctx)
	if err != nil {
		return 0, fmt.Errorf("list upstreams: %w", err)
	}
	upstreamMap := make(map[string]model.UpstreamProxy, len(upstreams))
	for _, u := range upstreams {
		upstreamMap[u.ID] = u
	}

	cfgData, err := singbox.GenerateConfig(mappings, upstreamMap)
	if err != nil {
		return 0, fmt.Errorf("generate sing-box config: %w", err)
	}
	if err := s.controller.ValidateAndWrite(ctx, cfgData); err != nil {
		return 0, err
	}
	return len(mappings), nil
}

func flushResponse(w http.ResponseWriter) {
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("invalid JSON body: %w", err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err.Error())
	case errors.Is(err, store.ErrPortConflict), errors.Is(err, store.ErrUpstreamInUse):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}
