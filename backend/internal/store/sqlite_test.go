package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"homeproxy/internal/model"
)

func openTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open(:memory:) failed: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestUpstreamCRUDAndBatch(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	u := &model.UpstreamProxy{
		Name:     "iproyal-us-1",
		Protocol: model.ProtocolHTTP,
		Host:     "geo.iproyal.com",
		Port:     12321,
		Username: "user1",
		Password: "secret",
	}
	if err := st.CreateUpstream(ctx, u); err != nil {
		t.Fatalf("CreateUpstream failed: %v", err)
	}
	if u.ID == "" {
		t.Fatal("expected generated ID")
	}

	got, err := st.GetUpstream(ctx, u.ID)
	if err != nil {
		t.Fatalf("GetUpstream failed: %v", err)
	}
	if got.Host != "geo.iproyal.com" || got.Port != 12321 || got.Status != model.UpstreamStatusUnknown {
		t.Fatalf("unexpected upstream: %+v", got)
	}

	if err := st.UpdateUpstreamHealth(ctx, u.ID, model.UpstreamStatusHealthy, "1.2.3.4", 85, 1700000000); err != nil {
		t.Fatalf("UpdateUpstreamHealth failed: %v", err)
	}
	got, _ = st.GetUpstream(ctx, u.ID)
	if got.Status != model.UpstreamStatusHealthy || got.ExitIP != "1.2.3.4" || got.LatencyMs != 85 {
		t.Fatalf("health update not persisted: %+v", got)
	}

	batch, err := st.BatchCreateUpstreams(ctx, []model.UpstreamProxy{
		{Protocol: model.ProtocolSOCKS5, Host: "10.0.0.1", Port: 1080},
		{Protocol: model.ProtocolHTTP, Host: "10.0.0.2", Port: 8080},
	})
	if err != nil {
		t.Fatalf("BatchCreateUpstreams failed: %v", err)
	}
	if len(batch) != 2 {
		t.Fatalf("expected 2 created, got %d", len(batch))
	}

	all, err := st.ListUpstreams(ctx)
	if err != nil {
		t.Fatalf("ListUpstreams failed: %v", err)
	}
	if len(all) != 3 {
		t.Fatalf("expected 3 upstreams, got %d", len(all))
	}

	if err := st.DeleteUpstream(ctx, batch[0].ID); err != nil {
		t.Fatalf("DeleteUpstream failed: %v", err)
	}
	if err := st.DeleteUpstream(ctx, "missing-id"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestMappingCRUDAndPortConflict(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	u1 := &model.UpstreamProxy{Protocol: model.ProtocolHTTP, Host: "proxy1.example.com", Port: 8001}
	u2 := &model.UpstreamProxy{Protocol: model.ProtocolSOCKS5, Host: "proxy2.example.com", Port: 8002}
	if err := st.CreateUpstream(ctx, u1); err != nil {
		t.Fatalf("CreateUpstream u1: %v", err)
	}
	if err := st.CreateUpstream(ctx, u2); err != nil {
		t.Fatalf("CreateUpstream u2: %v", err)
	}

	m1 := &model.PortMapping{
		Name:        "port-10001",
		ListenPort:  10001,
		InboundType: model.InboundShadowsocks,
		Credential:  "strong-pass",
		Method:      "aes-128-gcm",
		UpstreamID:  u1.ID,
		Enabled:     true,
		BlockQUIC:   true,
	}
	if err := st.CreateMapping(ctx, m1); err != nil {
		t.Fatalf("CreateMapping m1: %v", err)
	}

	// Duplicate listen_port must fail with ErrPortConflict.
	dup := &model.PortMapping{
		ListenPort:  10001,
		InboundType: model.InboundVLESS,
		Credential:  "11111111-1111-1111-1111-111111111111",
		UpstreamID:  u2.ID,
		Enabled:     true,
		BlockQUIC:   true,
	}
	if err := st.CreateMapping(ctx, dup); !errors.Is(err, ErrPortConflict) {
		t.Fatalf("expected ErrPortConflict on duplicate port, got %v", err)
	}

	// Non-existent upstream must fail with ErrInvalidInput.
	badFK := &model.PortMapping{
		ListenPort:  10002,
		InboundType: model.InboundVLESS,
		Credential:  "11111111-1111-1111-1111-111111111111",
		UpstreamID:  "nonexistent",
		Enabled:     true,
	}
	if err := st.CreateMapping(ctx, badFK); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on missing upstream, got %v", err)
	}

	// Deleting an upstream referenced by a mapping must fail with ErrUpstreamInUse.
	if err := st.DeleteUpstream(ctx, u1.ID); !errors.Is(err, ErrUpstreamInUse) {
		t.Fatalf("expected ErrUpstreamInUse, got %v", err)
	}

	m2 := &model.PortMapping{
		ListenPort:  10002,
		InboundType: model.InboundVLESS,
		Credential:  "22222222-2222-2222-2222-222222222222",
		UpstreamID:  u2.ID,
		Enabled:     false,
		BlockQUIC:   true,
	}
	if err := st.CreateMapping(ctx, m2); err != nil {
		t.Fatalf("CreateMapping m2: %v", err)
	}

	// Updating m2 to use m1's listen_port must fail with ErrPortConflict.
	m2.ListenPort = 10001
	if err := st.UpdateMapping(ctx, m2); !errors.Is(err, ErrPortConflict) {
		t.Fatalf("expected ErrPortConflict on update, got %v", err)
	}

	// Valid update to free port succeeds.
	m2.ListenPort = 10003
	m2.Enabled = true
	if err := st.UpdateMapping(ctx, m2); err != nil {
		t.Fatalf("UpdateMapping valid: %v", err)
	}

	enabled, err := st.ListEnabledMappings(ctx)
	if err != nil {
		t.Fatalf("ListEnabledMappings: %v", err)
	}
	if len(enabled) != 2 {
		t.Fatalf("expected 2 enabled mappings, got %d", len(enabled))
	}

	// Delete mapping then upstream succeeds.
	if err := st.DeleteMapping(ctx, m1.ID); err != nil {
		t.Fatalf("DeleteMapping m1: %v", err)
	}
	if err := st.DeleteUpstream(ctx, u1.ID); err != nil {
		t.Fatalf("DeleteUpstream u1 after mapping removed: %v", err)
	}
}

func TestStoreInputValidation(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	err := st.CreateUpstream(ctx, &model.UpstreamProxy{
		Protocol: "ftp",
		Host:     "example.com",
		Port:     8080,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid protocol, got %v", err)
	}

	err = st.CreateUpstream(ctx, &model.UpstreamProxy{
		Protocol: model.ProtocolHTTP,
		Host:     "example.com",
		Port:     70000,
	})
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for invalid port, got %v", err)
	}
}

func TestDirectMappingCRUDAndSwitch(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)

	// Create direct mapping with empty UpstreamID.
	m := &model.PortMapping{
		Name:        "direct-ss",
		ListenPort:  10010,
		InboundType: model.InboundShadowsocks,
		Credential:  "direct-pass",
		Method:      "aes-128-gcm",
		UpstreamID:  "",
		Enabled:     true,
		BlockQUIC:   true,
	}
	if err := st.CreateMapping(ctx, m); err != nil {
		t.Fatalf("CreateMapping direct failed: %v", err)
	}

	got, err := st.GetMapping(ctx, m.ID)
	if err != nil {
		t.Fatalf("GetMapping failed: %v", err)
	}
	if got.UpstreamID != "" {
		t.Fatalf("expected empty UpstreamID for direct mapping, got %q", got.UpstreamID)
	}

	// Switch direct -> upstream proxy -> back to direct.
	u := &model.UpstreamProxy{Protocol: model.ProtocolHTTP, Host: "127.0.0.1", Port: 8080}
	if err := st.CreateUpstream(ctx, u); err != nil {
		t.Fatalf("CreateUpstream: %v", err)
	}
	got.UpstreamID = u.ID
	if err := st.UpdateMapping(ctx, got); err != nil {
		t.Fatalf("UpdateMapping to upstream: %v", err)
	}
	// While referencing u, deleting u must still be blocked by FK.
	if err := st.DeleteUpstream(ctx, u.ID); !errors.Is(err, ErrUpstreamInUse) {
		t.Fatalf("expected ErrUpstreamInUse, got %v", err)
	}

	got.UpstreamID = ""
	if err := st.UpdateMapping(ctx, got); err != nil {
		t.Fatalf("UpdateMapping back to direct: %v", err)
	}
	got2, _ := st.GetMapping(ctx, m.ID)
	if got2.UpstreamID != "" {
		t.Fatalf("expected empty UpstreamID after switch back, got %q", got2.UpstreamID)
	}
	// Now u is unreferenced and can be deleted.
	if err := st.DeleteUpstream(ctx, u.ID); err != nil {
		t.Fatalf("DeleteUpstream after switching to direct: %v", err)
	}
}

func TestLegacyNotNullUpstreamMigration(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "legacy.db")
	legacyDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open legacy db: %v", err)
	}

	legacySchema := `
CREATE TABLE upstreams (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	protocol TEXT NOT NULL CHECK(protocol IN ('http', 'socks5')),
	host TEXT NOT NULL,
	port INTEGER NOT NULL CHECK(port BETWEEN 1 AND 65535),
	username TEXT NOT NULL DEFAULT '',
	password TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL DEFAULT 'unknown',
	exit_ip TEXT NOT NULL DEFAULT '',
	latency_ms INTEGER NOT NULL DEFAULT 0,
	last_checked_at INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE mappings (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	listen_port INTEGER NOT NULL UNIQUE CHECK(listen_port BETWEEN 1 AND 65535),
	inbound_type TEXT NOT NULL CHECK(inbound_type IN ('shadowsocks', 'vless')),
	credential TEXT NOT NULL,
	method TEXT NOT NULL DEFAULT '',
	upstream_id TEXT NOT NULL REFERENCES upstreams(id) ON DELETE RESTRICT,
	enabled INTEGER NOT NULL DEFAULT 1,
	block_quic INTEGER NOT NULL DEFAULT 1,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
INSERT INTO upstreams (id, name, protocol, host, port, created_at, updated_at)
VALUES ('up_legacy', 'legacy', 'http', '127.0.0.1', 8080, 100, 100);
INSERT INTO mappings (id, name, listen_port, inbound_type, credential, method, upstream_id, enabled, block_quic, created_at, updated_at)
VALUES ('map_legacy', 'legacy-port', 10001, 'shadowsocks', 'pw', 'aes-128-gcm', 'up_legacy', 1, 1, 100, 100);
`
	if _, err := legacyDB.Exec(legacySchema); err != nil {
		legacyDB.Close()
		t.Fatalf("init legacy schema: %v", err)
	}
	legacyDB.Close()

	// Opening via store.Open should migrate mappings.upstream_id to nullable while keeping existing rows & FK.
	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open legacy db failed: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	existing, err := st.GetMapping(ctx, "map_legacy")
	if err != nil {
		t.Fatalf("existing mapping lost after migration: %v", err)
	}
	if existing.UpstreamID != "up_legacy" || existing.ListenPort != 10001 {
		t.Fatalf("unexpected migrated mapping: %+v", existing)
	}

	// Direct mapping creation now succeeds.
	if err := st.CreateMapping(ctx, &model.PortMapping{
		ListenPort:  10002,
		InboundType: model.InboundVLESS,
		Credential:  "11111111-1111-1111-1111-111111111111",
		UpstreamID:  "",
		Enabled:     true,
		BlockQUIC:   true,
	}); err != nil {
		t.Fatalf("create direct mapping after migration failed: %v", err)
	}

	// Foreign key enforcement remains active for non-empty upstream_id.
	if err := st.CreateMapping(ctx, &model.PortMapping{
		ListenPort:  10003,
		InboundType: model.InboundVLESS,
		Credential:  "22222222-2222-2222-2222-222222222222",
		UpstreamID:  "nonexistent",
		Enabled:     true,
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for bad FK after migration, got %v", err)
	}
}
