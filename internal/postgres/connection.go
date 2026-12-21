package postgres

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	errInvalid     = errors.New("invalid PostgreSQL settings")
	errUnavailable = errors.New("PostgreSQL is unavailable")
	errDenied      = errors.New("PostgreSQL declined authentication or permission")
	errConflict    = errors.New("PostgreSQL identity or state has changed")
	namePattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,47}$`)
	hostPattern    = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]{0,252}$`)
	dockerID       = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

type Endpoint struct {
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Maintenance string `json:"maintenanceDatabase"`
	User        string `json:"username"`
	TLS         string `json:"tls"`
}

func identifier(value string) bool {
	return len(value) > 0 && len(value) <= 63 && utf8.ValidString(value) && strings.TrimSpace(value) == value &&
		strings.IndexFunc(value, unicode.IsControl) == -1
}

func privateHost(host string) bool {
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Zone() == "" && (addr.IsLoopback() || addr.IsPrivate())
}

func (e Endpoint) valid() bool {
	_, ipErr := netip.ParseAddr(e.Host)
	if (ipErr != nil && !hostPattern.MatchString(e.Host)) || e.Port < 1 || e.Port > 65535 ||
		!identifier(e.User) || !identifier(e.Maintenance) {
		return false
	}
	return e.TLS == "verify-full" || e.TLS == "disable" && privateHost(e.Host)
}

func (e Endpoint) connect(ctx context.Context, password, database string) (*pgx.Conn, error) {
	return e.connectWithNotices(ctx, password, database, nil)
}

func (e Endpoint) connectWithNotices(ctx context.Context, password, database string, notices pgconn.NoticeHandler) (*pgx.Conn, error) {
	if database == "" {
		database = e.Maintenance
	}
	u := url.URL{Scheme: "postgres", Host: net.JoinHostPort(e.Host, strconv.Itoa(e.Port)), Path: "/" + database, RawPath: "/" + url.PathEscape(database), User: url.User(e.User)}
	u.RawQuery = url.Values{"sslmode": {e.TLS}, "connect_timeout": {"4"}}.Encode()
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, errInvalid
	}
	cfg.Password = password
	cfg.Fallbacks = nil
	cfg.OnNotice = notices
	cfg.RuntimeParams = map[string]string{"application_name": "InfraLite", "statement_timeout": "5000", "lock_timeout": "2000", "search_path": "pg_catalog", "standard_conforming_strings": "on"}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, providerError(err)
	}
	return conn, nil
}

func closeConnection(conn *pgx.Conn) {
	ctx, done := context.WithTimeout(context.Background(), 2*time.Second)
	defer done()
	_ = conn.Close(ctx)
}

func providerError(err error) error {
	if errors.Is(err, errDenied) || errors.Is(err, errInvalid) || errors.Is(err, errConflict) {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "28P01", "28000", "42501":
			return errDenied
		case "42P04", "42710", "55006", "2BP01", "23505", "42704", "3D000":
			return errConflict
		case "42601", "22023":
			return errInvalid
		}
	}
	return errUnavailable
}

type Capabilities struct {
	Version        string   `json:"version"`
	Storage        int64    `json:"storageBytes"`
	Connections    int      `json:"connections"`
	MaxConnections int      `json:"maxConnections"`
	CreateDatabase bool     `json:"createDatabase"`
	CreateRole     bool     `json:"createRole"`
	Superuser      bool     `json:"superuser"`
	Reasons        []string `json:"reasons"`
}

func observe(ctx context.Context, conn *pgx.Conn) (Capabilities, string, error) {
	c := Capabilities{Reasons: []string{}}
	var canReadIdentity bool
	err := conn.QueryRow(ctx, `SELECT current_setting('server_version'), (SELECT count(*) FROM pg_stat_activity WHERE backend_type='client backend'),
	current_setting('max_connections')::int, rolsuper OR rolcreatedb, rolsuper OR rolcreaterole, rolsuper,
	has_function_privilege(current_user, 'pg_catalog.pg_control_system()', 'EXECUTE')
	FROM pg_roles WHERE rolname=current_user`).Scan(&c.Version, &c.Connections, &c.MaxConnections, &c.CreateDatabase, &c.CreateRole, &c.Superuser, &canReadIdentity)
	if err != nil {
		return c, "", providerError(err)
	}
	_ = conn.QueryRow(ctx, `SELECT pg_database_size(current_database())`).Scan(&c.Storage)
	var identity string
	if canReadIdentity {
		_ = conn.QueryRow(ctx, `SELECT system_identifier::text FROM pg_control_system()`).Scan(&identity)
	}
	if !c.CreateDatabase {
		c.Reasons = append(c.Reasons, "This operator lacks CREATEDB.")
	}
	if !c.CreateRole {
		c.Reasons = append(c.Reasons, "This operator lacks CREATEROLE.")
	}
	if identity == "" {
		c.Reasons = append(c.Reasons, "Cluster identity is unavailable. Provisioning changes on this endpoint are disabled.")
		c.CreateDatabase = false
		c.CreateRole = false
	}
	return c, identity, nil
}
