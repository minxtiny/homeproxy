package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"homeproxy/internal/api"
	"homeproxy/internal/health"
	"homeproxy/internal/model"
	"homeproxy/internal/singbox"
	"homeproxy/internal/store"
)

func main() {
	listenAddr := envOrDefault("HOMEPROXY_LISTEN", ":8080")
	dbPath := envOrDefault("HOMEPROXY_DB_PATH", "homeproxy.db")
	singboxBin := envOrDefault("HOMEPROXY_SINGBOX_BIN", "sing-box")
	singboxConfig := envOrDefault("HOMEPROXY_SINGBOX_CONFIG", "singbox.json")
	probeURL := os.Getenv("HOMEPROXY_PROBE_URL")
	adminToken := os.Getenv("HOMEPROXY_ADMIN_TOKEN")
	if adminToken == "" {
		log.Println("WARNING: HOMEPROXY_ADMIN_TOKEN is not set; all protected API requests will return 401")
	}

	st, err := store.Open(dbPath)
	if err != nil {
		log.Fatalf("failed to open store: %v", err)
	}
	defer st.Close()

	runner := singbox.NewRunner(singboxBin)
	defer func() {
		if err := runner.Stop(); err != nil {
			log.Printf("error stopping sing-box: %v", err)
		}
	}()

	ctrl := &api.SingboxController{
		BinPath:    singboxBin,
		ConfigPath: singboxConfig,
		Runner:     runner,
	}
	defer ctrl.Close()

	if err := syncInitialConfig(context.Background(), st, ctrl); err != nil {
		log.Printf("WARNING: initial sing-box startup failed: %v", err)
	}

	prober := health.NewProber(probeURL)
	srv := api.NewServer(st, prober, ctrl, adminToken)
	srv.SetServerHost(os.Getenv("HOMEPROXY_SERVER_HOST"))
	srv.SetStaticDir(os.Getenv("HOMEPROXY_STATIC_DIR"))

	httpSrv := &http.Server{
		Addr:              listenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("homeproxy control plane listening on %s", listenAddr)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	select {
	case sig := <-sigCh:
		log.Printf("received signal %s, shutting down", sig)
	case err := <-errCh:
		if err != nil {
			log.Fatalf("http server error: %v", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := httpSrv.Shutdown(shutdownCtx); err != nil {
		log.Printf("http shutdown error: %v", err)
	}
}

func syncInitialConfig(ctx context.Context, st *store.Store, ctrl *api.SingboxController) error {
	mappings, err := st.ListEnabledMappings(ctx)
	if err != nil {
		return err
	}
	upstreams, err := st.ListUpstreams(ctx)
	if err != nil {
		return err
	}
	upstreamMap := make(map[string]model.UpstreamProxy, len(upstreams))
	for _, u := range upstreams {
		upstreamMap[u.ID] = u
	}
	cfgData, err := singbox.GenerateConfig(mappings, upstreamMap)
	if err != nil {
		return err
	}
	return ctrl.ApplyAndReload(ctx, cfgData, len(mappings))
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
