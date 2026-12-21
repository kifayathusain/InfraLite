package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/go-chi/chi/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type passwordCheck interface {
	Reauthenticate(http.ResponseWriter, *http.Request, string) bool
}

type connectionRequest struct {
	Role          string `json:"role"`
	Database      string `json:"database"`
	Endpoint      string `json:"endpoint"`
	TunnelPort    int    `json:"tunnelPort,omitempty"`
	Reveal        bool   `json:"reveal,omitempty"`
	AdminPassword string `json:"adminPassword,omitempty"`
}

type connectionDetails struct {
	Endpoint         string            `json:"endpoint"`
	Host             string            `json:"host"`
	Port             int               `json:"port"`
	TLS              string            `json:"tls"`
	TunnelTarget     string            `json:"tunnelTarget,omitempty"`
	CredentialStatus string            `json:"credentialStatus"`
	PgAdmin          string            `json:"pgAdmin,omitempty"`
	Formats          map[string]string `json:"formats"`
}

func (s *Service) ConnectionSettings(auth passwordCheck, pgAdmin string) error {
	s.reauth = auth
	if pgAdmin == "" {
		return nil
	}
	u, err := url.Parse(pgAdmin)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return errInvalid
	}
	ip, _ := netip.ParseAddr(u.Hostname())
	if u.Scheme != "https" && !(u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || ip.IsLoopback())) {
		return errInvalid
	}
	s.pgAdmin = u.String()
	return nil
}

func clientEndpoint(i Instance, in connectionRequest) (connectionDetails, error) {
	out := connectionDetails{Endpoint: in.Endpoint, Host: i.Host, Port: i.Port, TLS: i.TLS, CredentialStatus: "unknown"}
	switch in.Endpoint {
	case "registered":
		if i.PrivateName != "" || in.TunnelPort != 0 {
			return out, errInvalid
		}
	case "private":
		if i.PrivateName == "" || in.TunnelPort != 0 {
			return out, errInvalid
		}
		out.Host = i.PrivateName
	case "tunnel":
		if in.TunnelPort < 1 || in.TunnelPort > 65535 {
			return out, errInvalid
		}
		out.TunnelTarget = net.JoinHostPort(i.Host, strconv.Itoa(i.Port))
		out.Host = "127.0.0.1"
		out.Port = in.TunnelPort
	default:
		return out, errInvalid
	}
	return out, nil
}

func (s *Service) connections(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var in connectionRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	if !identifier(in.Role) || !identifier(in.Database) || !in.Reveal && in.AdminPassword != "" {
		replyError(w, r, errInvalid)
		return
	}
	ctx, done := context.WithTimeout(r.Context(), 12*time.Second)
	defer done()
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	if in.Endpoint == "tunnel" && i.PrivateName != "" {
		i.Endpoint, err = s.liveEndpoint(ctx, i)
		if err != nil {
			replyError(w, r, err)
			return
		}
	}
	out, err := clientEndpoint(i, in)
	if err != nil {
		replyError(w, r, err)
		return
	}
	conn, err := s.open(ctx, i, "")
	if err != nil {
		replyError(w, r, err)
		return
	}
	defer closeConnection(conn)
	if i.identity != "" {
		var identity string
		if err = conn.QueryRow(ctx, "SELECT system_identifier::text FROM pg_control_system()").Scan(&identity); err != nil || identity != i.identity {
			replyError(w, r, errConflict)
			return
		}
	}
	role, err := scanRole(conn.QueryRow(ctx, roleFacts+" WHERE r.rolname=$1", in.Role))
	if err != nil {
		replyError(w, r, roleLookupError(err))
		return
	}
	var databaseExists bool
	if err = conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname=$1 AND datallowconn AND NOT datistemplate)", in.Database).Scan(&databaseExists); err != nil {
		replyError(w, r, providerError(err))
		return
	}
	if !databaseExists || !role.Login {
		replyError(w, r, errInvalid)
		return
	}
	purpose, secret := "", ""
	if role.Name == i.User {
		purpose, secret = instancePurpose(i.ID), i.secret
	} else {
		role = s.roleManaged(ctx, i, role)
		if role.SavedPassword {
			purpose, secret = rolePurpose(i, role.Name), role.secret
		}
	}
	var password string
	if secret != "" {
		out.CredentialStatus = "hidden"
		if in.Reveal {
			if s.reauth == nil {
				replyError(w, r, errUnavailable)
				return
			}
			if !s.reauth.Reauthenticate(w, r.WithContext(ctx), in.AdminPassword) {
				return
			}
			cleartext, err := s.secrets.Open(ctx, s.db, secret, purpose)
			if err != nil {
				replyError(w, r, err)
				return
			}
			defer clear(cleartext)
			password = string(cleartext)
			if err = platform.Audit(ctx, s.db, platform.Actor(ctx), "postgres.reveal", i.ID, "succeeded", w.Header().Get("X-Request-ID"), time.Now()); err != nil {
				replyError(w, r, err)
				return
			}
			out.CredentialStatus = "revealed"
		}
	}
	out.Formats = connectionFormats(out, in.Role, in.Database, password)
	out.PgAdmin = s.pgAdmin
	platform.JSON(w, 200, out)
}

func connectionFormats(endpoint connectionDetails, role, database, password string) map[string]string {
	port := strconv.Itoa(endpoint.Port)
	address := net.JoinHostPort(endpoint.Host, port)
	uri := url.URL{Scheme: "postgresql", Host: address, Path: "/" + database, RawPath: "/" + url.PathEscape(database), User: url.User(role)}
	if password != "" {
		uri.User = url.UserPassword(role, password)
	}
	uri.RawQuery = url.Values{"sslmode": {endpoint.TLS}}.Encode()
	sqlalchemy := uri
	sqlalchemy.Scheme = "postgresql+psycopg"
	jdbc := uri
	jdbc.User = nil
	node := map[string]any{"host": endpoint.Host, "port": endpoint.Port, "user": role, "database": database, "ssl": false}
	sslMode := "Disable"
	if endpoint.TLS == "verify-full" {
		node["ssl"] = map[string]bool{"rejectUnauthorized": true}
		sslMode = "VerifyFull"
	}
	npgsql := []string{"Host=" + connectionValue(endpoint.Host), "Port=" + port, "Database=" + connectionValue(database),
		"Username=" + connectionValue(role), "SSL Mode=" + sslMode}
	env := []string{"export PGHOST=" + shellValue(endpoint.Host), "export PGPORT=" + port, "export PGDATABASE=" + shellValue(database),
		"export PGUSER=" + shellValue(role), "export PGSSLMODE=" + endpoint.TLS}
	properties := []string{"user=" + javaValue(role)}
	if password != "" {
		node["password"] = password
		npgsql = append(npgsql, "Password="+connectionValue(password))
		env = append(env, "export PGPASSWORD="+shellValue(password))
		properties = append(properties, "password="+javaValue(password))
	}
	nodeConfig, _ := json.MarshalIndent(node, "", "  ")
	return map[string]string{
		"uri": uri.String(), "sqlalchemy": sqlalchemy.String(), "jdbc": "jdbc:" + jdbc.String() + "\n" + strings.Join(properties, "\n"),
		"npgsql": strings.Join(npgsql, ";"), "node": string(nodeConfig), "env": strings.Join(env, "\n"),
	}
}

func connectionValue(v string) string { return `"` + strings.ReplaceAll(v, `"`, `""`) + `"` }
func shellValue(v string) string      { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }

func javaValue(value string) string {
	var out strings.Builder
	for _, unit := range utf16.Encode([]rune(value)) {
		switch unit {
		case '\\', ' ', '=', ':', '#', '!':
			out.WriteByte('\\')
			out.WriteByte(byte(unit))
		default:
			if unit < 32 || unit > 126 {
				fmt.Fprintf(&out, "\\u%04X", unit)
			} else {
				out.WriteByte(byte(unit))
			}
		}
	}
	return out.String()
}
