package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"homeproxy/internal/model"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound      = errors.New("record not found")
	ErrPortConflict  = errors.New("listen port is already in use")
	ErrUpstreamInUse = errors.New("upstream proxy is referenced by port mappings")
	ErrInvalidInput  = errors.New("invalid input")
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS upstreams (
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

CREATE TABLE IF NOT EXISTS mappings (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	listen_port INTEGER NOT NULL UNIQUE CHECK(listen_port BETWEEN 1 AND 65535),
	inbound_type TEXT NOT NULL CHECK(inbound_type IN ('shadowsocks', 'vless')),
	credential TEXT NOT NULL,
	method TEXT NOT NULL DEFAULT '',
	upstream_id TEXT REFERENCES upstreams(id) ON DELETE RESTRICT,
	enabled INTEGER NOT NULL DEFAULT 1,
	block_quic INTEGER NOT NULL DEFAULT 1,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
`

// Store provides SQLite persistence for upstream proxies and port mappings.
type Store struct {
	db *sql.DB
}

// Open opens (or creates) the SQLite database at dbPath and runs schema migrations.
func Open(dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, fmt.Errorf("%w: db path is required", ErrInvalidInput)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}

	// Keep a single connection so :memory: databases persist across queries
	// and PRAGMA settings apply consistently without write contention.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		db.Close()
		return nil, fmt.Errorf("enable foreign keys: %w", err)
	}

	if dbPath != ":memory:" {
		if _, err := db.Exec("PRAGMA journal_mode = WAL;"); err != nil {
			db.Close()
			return nil, fmt.Errorf("enable wal mode: %w", err)
		}
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}

	if err := migrateMappingsNullableUpstream(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate mappings schema: %w", err)
	}

	return &Store{db: db}, nil
}

func migrateMappingsNullableUpstream(db *sql.DB) error {
	rows, err := db.Query("PRAGMA table_info(mappings)")
	if err != nil {
		return err
	}
	var needsMigration bool
	for rows.Next() {
		var cid, notnull, pk int
		var name, colType string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &colType, &notnull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "upstream_id" && notnull == 1 {
			needsMigration = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	if !needsMigration {
		return nil
	}

	// PRAGMA foreign_keys must be toggled outside a transaction in SQLite.
	if _, err := db.Exec("PRAGMA foreign_keys = OFF;"); err != nil {
		return err
	}
	defer func() {
		_, _ = db.Exec("PRAGMA foreign_keys = ON;")
	}()

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	const migrateSQL = `
CREATE TABLE mappings_new (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	listen_port INTEGER NOT NULL UNIQUE CHECK(listen_port BETWEEN 1 AND 65535),
	inbound_type TEXT NOT NULL CHECK(inbound_type IN ('shadowsocks', 'vless')),
	credential TEXT NOT NULL,
	method TEXT NOT NULL DEFAULT '',
	upstream_id TEXT REFERENCES upstreams(id) ON DELETE RESTRICT,
	enabled INTEGER NOT NULL DEFAULT 1,
	block_quic INTEGER NOT NULL DEFAULT 1,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
INSERT INTO mappings_new (
	id, name, listen_port, inbound_type, credential, method,
	upstream_id, enabled, block_quic, created_at, updated_at
)
SELECT
	id, name, listen_port, inbound_type, credential, method,
	NULLIF(upstream_id, ''), enabled, block_quic, created_at, updated_at
FROM mappings;
DROP TABLE mappings;
ALTER TABLE mappings_new RENAME TO mappings;
`
	if _, err := tx.Exec(migrateSQL); err != nil {
		return err
	}
	return tx.Commit()
}

// Close closes the underlying database connection.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	return s.db.Close()
}

// CreateUpstream inserts a new upstream proxy record.
func (s *Store) CreateUpstream(ctx context.Context, u *model.UpstreamProxy) error {
	if err := validateUpstream(u); err != nil {
		return err
	}

	now := time.Now().Unix()
	prepareNewUpstream(u, now)

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO upstreams (
			id, name, protocol, host, port, username, password,
			status, exit_ip, latency_ms, last_checked_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Name, u.Protocol, u.Host, u.Port, u.Username, u.Password,
		u.Status, u.ExitIP, u.LatencyMs, u.LastCheckedAt, u.CreatedAt, u.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert upstream: %w", err)
	}
	return nil
}

// BatchCreateUpstreams inserts multiple upstream proxies atomically in a single transaction.
func (s *Store) BatchCreateUpstreams(ctx context.Context, items []model.UpstreamProxy) ([]model.UpstreamProxy, error) {
	if len(items) == 0 {
		return nil, nil
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(ctx, `
		INSERT INTO upstreams (
			id, name, protocol, host, port, username, password,
			status, exit_ip, latency_ms, last_checked_at, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return nil, fmt.Errorf("prepare batch insert: %w", err)
	}
	defer stmt.Close()

	now := time.Now().Unix()
	created := make([]model.UpstreamProxy, len(items))
	for i := range items {
		u := items[i]
		if err := validateUpstream(&u); err != nil {
			return nil, fmt.Errorf("item %d: %w", i, err)
		}
		prepareNewUpstream(&u, now)

		if _, err := stmt.ExecContext(ctx,
			u.ID, u.Name, u.Protocol, u.Host, u.Port, u.Username, u.Password,
			u.Status, u.ExitIP, u.LatencyMs, u.LastCheckedAt, u.CreatedAt, u.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("insert item %d: %w", i, err)
		}
		created[i] = u
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit batch insert: %w", err)
	}
	return created, nil
}

// GetUpstream retrieves an upstream proxy by ID.
func (s *Store) GetUpstream(ctx context.Context, id string) (*model.UpstreamProxy, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, protocol, host, port, username, password,
		       status, exit_ip, latency_ms, last_checked_at, created_at, updated_at
		FROM upstreams
		WHERE id = ?`, id)

	u, err := scanUpstream(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get upstream: %w", err)
	}
	return u, nil
}

// ListUpstreams returns all upstream proxies ordered by creation time descending.
func (s *Store) ListUpstreams(ctx context.Context) ([]model.UpstreamProxy, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, protocol, host, port, username, password,
		       status, exit_ip, latency_ms, last_checked_at, created_at, updated_at
		FROM upstreams
		ORDER BY created_at DESC, id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list upstreams: %w", err)
	}
	defer rows.Close()

	var list []model.UpstreamProxy
	for rows.Next() {
		u, err := scanUpstream(rows)
		if err != nil {
			return nil, fmt.Errorf("scan upstream: %w", err)
		}
		list = append(list, *u)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate upstreams: %w", err)
	}
	return list, nil
}

// UpdateUpstreamHealth updates health check fields for an upstream proxy.
func (s *Store) UpdateUpstreamHealth(ctx context.Context, id, status, exitIP string, latencyMs, checkedAt int64) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE upstreams
		SET status = ?, exit_ip = ?, latency_ms = ?, last_checked_at = ?, updated_at = ?
		WHERE id = ?`,
		status, exitIP, latencyMs, checkedAt, time.Now().Unix(), id,
	)
	if err != nil {
		return fmt.Errorf("update upstream health: %w", err)
	}
	return checkRowsAffected(res)
}

// DeleteUpstream deletes an upstream proxy if it is not referenced by any port mapping.
func (s *Store) DeleteUpstream(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM upstreams WHERE id = ?`, id)
	if err != nil {
		if isForeignKeyErr(err) {
			return ErrUpstreamInUse
		}
		return fmt.Errorf("delete upstream: %w", err)
	}
	return checkRowsAffected(res)
}

// CreateMapping inserts a new port mapping, enforcing listen_port uniqueness and upstream existence.
func (s *Store) CreateMapping(ctx context.Context, m *model.PortMapping) error {
	if err := validateMapping(m); err != nil {
		return err
	}

	now := time.Now().Unix()
	if m.ID == "" {
		m.ID = generateID("map")
	}
	if m.Name == "" {
		m.Name = fmt.Sprintf("%s-%d", m.InboundType, m.ListenPort)
	}
	m.CreatedAt = now
	m.UpdatedAt = now

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO mappings (
			id, name, listen_port, inbound_type, credential, method,
			upstream_id, enabled, block_quic, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.Name, m.ListenPort, m.InboundType, m.Credential, m.Method,
		nullableString(m.UpstreamID), boolToInt(m.Enabled), boolToInt(m.BlockQUIC), m.CreatedAt, m.UpdatedAt,
	)
	if err != nil {
		return classifyMappingErr("insert mapping", err)
	}
	return nil
}

// GetMapping retrieves a port mapping by ID.
func (s *Store) GetMapping(ctx context.Context, id string) (*model.PortMapping, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, listen_port, inbound_type, credential, method,
		       upstream_id, enabled, block_quic, created_at, updated_at
		FROM mappings
		WHERE id = ?`, id)

	m, err := scanMapping(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get mapping: %w", err)
	}
	return m, nil
}

// ListMappings returns all port mappings ordered by listen_port ascending.
func (s *Store) ListMappings(ctx context.Context) ([]model.PortMapping, error) {
	return s.queryMappings(ctx, `
		SELECT id, name, listen_port, inbound_type, credential, method,
		       upstream_id, enabled, block_quic, created_at, updated_at
		FROM mappings
		ORDER BY listen_port ASC`)
}

// ListEnabledMappings returns all enabled port mappings ordered by listen_port ascending.
func (s *Store) ListEnabledMappings(ctx context.Context) ([]model.PortMapping, error) {
	return s.queryMappings(ctx, `
		SELECT id, name, listen_port, inbound_type, credential, method,
		       upstream_id, enabled, block_quic, created_at, updated_at
		FROM mappings
		WHERE enabled = 1
		ORDER BY listen_port ASC`)
}

// UpdateMapping updates an existing port mapping, enforcing listen_port uniqueness.
func (s *Store) UpdateMapping(ctx context.Context, m *model.PortMapping) error {
	if strings.TrimSpace(m.ID) == "" {
		return fmt.Errorf("%w: mapping id is required", ErrInvalidInput)
	}
	if err := validateMapping(m); err != nil {
		return err
	}

	m.UpdatedAt = time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `
		UPDATE mappings
		SET name = ?, listen_port = ?, inbound_type = ?, credential = ?, method = ?,
		    upstream_id = ?, enabled = ?, block_quic = ?, updated_at = ?
		WHERE id = ?`,
		m.Name, m.ListenPort, m.InboundType, m.Credential, m.Method,
		nullableString(m.UpstreamID), boolToInt(m.Enabled), boolToInt(m.BlockQUIC), m.UpdatedAt, m.ID,
	)
	if err != nil {
		return classifyMappingErr("update mapping", err)
	}
	return checkRowsAffected(res)
}

// DeleteMapping removes a port mapping by ID.
func (s *Store) DeleteMapping(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM mappings WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete mapping: %w", err)
	}
	return checkRowsAffected(res)
}

func (s *Store) queryMappings(ctx context.Context, query string) ([]model.PortMapping, error) {
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query mappings: %w", err)
	}
	defer rows.Close()

	var list []model.PortMapping
	for rows.Next() {
		m, err := scanMapping(rows)
		if err != nil {
			return nil, fmt.Errorf("scan mapping: %w", err)
		}
		list = append(list, *m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate mappings: %w", err)
	}
	return list, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanUpstream(s rowScanner) (*model.UpstreamProxy, error) {
	var u model.UpstreamProxy
	err := s.Scan(
		&u.ID, &u.Name, &u.Protocol, &u.Host, &u.Port, &u.Username, &u.Password,
		&u.Status, &u.ExitIP, &u.LatencyMs, &u.LastCheckedAt, &u.CreatedAt, &u.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func scanMapping(s rowScanner) (*model.PortMapping, error) {
	var m model.PortMapping
	var upstreamID sql.NullString
	var enabled, blockQUIC int
	err := s.Scan(
		&m.ID, &m.Name, &m.ListenPort, &m.InboundType, &m.Credential, &m.Method,
		&upstreamID, &enabled, &blockQUIC, &m.CreatedAt, &m.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	m.UpstreamID = upstreamID.String
	m.Enabled = enabled != 0
	m.BlockQUIC = blockQUIC != 0
	return &m, nil
}

func validateUpstream(u *model.UpstreamProxy) error {
	if u == nil {
		return fmt.Errorf("%w: upstream is nil", ErrInvalidInput)
	}
	if !model.IsValidProtocol(u.Protocol) {
		return fmt.Errorf("%w: unsupported protocol %q", ErrInvalidInput, u.Protocol)
	}
	if strings.TrimSpace(u.Host) == "" {
		return fmt.Errorf("%w: host is required", ErrInvalidInput)
	}
	if !model.IsValidPort(u.Port) {
		return fmt.Errorf("%w: invalid port %d", ErrInvalidInput, u.Port)
	}
	return nil
}

func prepareNewUpstream(u *model.UpstreamProxy, now int64) {
	if u.ID == "" {
		u.ID = generateID("up")
	}
	if u.Name == "" {
		u.Name = fmt.Sprintf("%s:%d", u.Host, u.Port)
	}
	if u.Status == "" {
		u.Status = model.UpstreamStatusUnknown
	}
	u.CreatedAt = now
	u.UpdatedAt = now
}

func validateMapping(m *model.PortMapping) error {
	if m == nil {
		return fmt.Errorf("%w: mapping is nil", ErrInvalidInput)
	}
	if !model.IsValidPort(m.ListenPort) {
		return fmt.Errorf("%w: invalid listen_port %d", ErrInvalidInput, m.ListenPort)
	}
	if !model.IsValidInboundType(m.InboundType) {
		return fmt.Errorf("%w: unsupported inbound_type %q", ErrInvalidInput, m.InboundType)
	}
	if strings.TrimSpace(m.Credential) == "" {
		return fmt.Errorf("%w: credential is required", ErrInvalidInput)
	}
	m.UpstreamID = strings.TrimSpace(m.UpstreamID)
	return nil
}

func nullableString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}

func classifyMappingErr(op string, err error) error {
	msg := err.Error()
	if strings.Contains(msg, "UNIQUE constraint failed") {
		return ErrPortConflict
	}
	if isForeignKeyErr(err) {
		return fmt.Errorf("%w: referenced upstream does not exist", ErrInvalidInput)
	}
	return fmt.Errorf("%s: %w", op, err)
}

func isForeignKeyErr(err error) bool {
	return strings.Contains(err.Error(), "FOREIGN KEY constraint failed")
}

func checkRowsAffected(res sql.Result) error {
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func generateID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(b[:]))
}
