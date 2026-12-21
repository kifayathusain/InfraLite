package postgres

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type Database struct {
	Name      string `json:"name"`
	Owner     string `json:"owner"`
	Size      *int64 `json:"sizeBytes"`
	Sessions  int    `json:"sessions"`
	Managed   bool   `json:"managed"`
	Protected bool   `json:"protected"`
	oid       uint32
}

type databaseRequest struct {
	Name         string `json:"name"`
	Owner        string `json:"owner,omitempty"`
	Confirmation string `json:"confirmation,omitempty"`
	ConfirmName  string `json:"confirmName,omitempty"`
}

const databaseFacts = `SELECT datname,pg_get_userbyid(datdba),datistemplate OR NOT datallowconn,oid,
	(SELECT count(*) FROM pg_stat_activity WHERE datid=d.oid AND backend_type='client backend'),
	CASE WHEN datallowconn AND has_database_privilege(current_user, d.oid, 'CONNECT') THEN pg_database_size(d.oid) END
	FROM pg_database d`

func scanDatabase(row scanner, i Instance) (Database, error) {
	var d Database
	err := row.Scan(&d.Name, &d.Owner, &d.Protected, &d.oid, &d.Sessions, &d.Size)
	d.Protected = d.Protected || d.Name == i.Maintenance || d.Name == "postgres" || d.Name == "template0" || d.Name == "template1"
	return d, err
}

func databaseName(i Instance, name string) bool {
	return identifier(name) && name != i.Maintenance && name != "postgres" && !strings.HasPrefix(strings.ToLower(name), "template")
}

func quote(name string) string { return pgx.Identifier{name}.Sanitize() }

func (s *Service) dbRoutes(r chi.Router) {
	r.Get("/instances/{id}/databases", s.databases)
	r.Post("/instances/{id}/databases", func(w http.ResponseWriter, r *http.Request) { s.queueDatabase(w, r, "postgres.database-create") })
	r.Post("/instances/{id}/databases/owner", func(w http.ResponseWriter, r *http.Request) { s.queueDatabase(w, r, "postgres.database-owner") })
	r.Post("/instances/{id}/databases/drop-preview", s.previewDrop)
	r.Post("/instances/{id}/databases/drop", func(w http.ResponseWriter, r *http.Request) { s.queueDatabase(w, r, "postgres.database-drop") })
}

func (s *Service) databases(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 9*time.Second)
	defer done()
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	limit := 50
	if n := r.URL.Query().Get("limit"); n != "" {
		parsed, err := strconv.Atoi(n)
		if err != nil || parsed < 1 || parsed > 200 {
			replyError(w, r, errInvalid)
			return
		}
		limit = parsed
	}
	cursor := r.URL.Query().Get("cursor")
	if cursor != "" && !identifier(cursor) {
		replyError(w, r, errInvalid)
		return
	}
	conn, err := s.open(ctx, i, "")
	if err != nil {
		replyError(w, r, err)
		return
	}
	defer closeConnection(conn)
	rows, err := conn.Query(ctx, databaseFacts+` WHERE datname>$1 ORDER BY datname LIMIT $2`, cursor, limit+1)
	if err != nil {
		replyError(w, r, providerError(err))
		return
	}
	items := []Database{}
	for rows.Next() {
		d, err := scanDatabase(rows, i)
		if err != nil {
			rows.Close()
			replyError(w, r, providerError(err))
			return
		}
		items = append(items, d)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		replyError(w, r, providerError(err))
		return
	}
	for n := range items {
		items[n].Managed = s.ownsDatabase(ctx, i, items[n])
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		next = items[len(items)-1].Name
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}

func (s *Service) ownsDatabase(ctx context.Context, i Instance, d Database) bool {
	var owner string
	return !d.Protected && s.db.QueryRowContext(ctx, "SELECT owner FROM postgres_databases WHERE instance_id=? AND name=? AND oid=?", i.ID, d.Name, d.oid).Scan(&owner) == nil && owner == d.Owner
}

func (s *Service) mutationConn(ctx context.Context, i Instance, database string) (*pgx.Conn, error) {
	return s.mutationConnWithNotices(ctx, i, database, nil)
}

func (s *Service) mutationConnWithNotices(ctx context.Context, i Instance, database string, notices pgconn.NoticeHandler) (*pgx.Conn, error) {
	if i.identity == "" {
		return nil, errDenied
	}
	conn, err := s.openWithNotices(ctx, i, database, notices)
	if err != nil {
		return nil, err
	}
	var identity string
	if err = conn.QueryRow(ctx, "SELECT system_identifier::text FROM pg_control_system()").Scan(&identity); err != nil || identity != i.identity {
		closeConnection(conn)
		return nil, errConflict
	}
	return conn, nil
}

func (s *Service) queueDatabase(w http.ResponseWriter, r *http.Request, operation string) {
	var in databaseRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	i, err := s.instance(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	if !databaseName(i, in.Name) || in.Owner != "" && !identifier(in.Owner) ||
		operation == "postgres.database-owner" && in.Owner == "" ||
		operation == "postgres.database-drop" && (!dockerID.MatchString(in.Confirmation) || in.ConfirmName != in.Name) {
		replyError(w, r, errInvalid)
		return
	}
	if i.identity == "" {
		replyError(w, r, errDenied)
		return
	}
	platform.Queue(w, r, s.jobs, operation, "postgres:"+i.ID, in)
}

func previewHash(token string) string {
	value := sha256.Sum256([]byte(token))
	return hex.EncodeToString(value[:])
}

func (s *Service) previewDrop(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 9*time.Second)
	defer done()
	var in databaseRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	if !databaseName(i, in.Name) {
		replyError(w, r, errInvalid)
		return
	}
	conn, err := s.mutationConn(ctx, i, "")
	if err != nil {
		replyError(w, r, err)
		return
	}
	defer closeConnection(conn)
	d, err := scanDatabase(conn.QueryRow(ctx, databaseFacts+" WHERE datname=$1", in.Name), i)
	if err != nil || !s.ownsDatabase(ctx, i, d) || d.Sessions != 0 {
		replyError(w, r, errConflict)
		return
	}
	now := time.Now().UTC()
	token := platform.RandomToken()
	expires := now.Add(3 * time.Minute)
	if _, err = s.db.ExecContext(ctx, "DELETE FROM postgres_drop_previews WHERE expires<=?", now.Unix()); err != nil {
		replyError(w, r, err)
		return
	}
	if _, err = s.db.ExecContext(ctx, "INSERT INTO postgres_drop_previews(token,actor,instance_id,name,oid,owner,expires) VALUES(?,?,?,?,?,?,?)",
		previewHash(token), platform.Actor(ctx), i.ID, d.Name, d.oid, d.Owner, expires.Unix()); err != nil {
		replyError(w, r, err)
		return
	}
	platform.JSON(w, 200, map[string]any{"database": d, "confirmation": token, "expiresAt": expires})
}

func (s *Service) executeDatabase(ctx context.Context, job platform.Job) platform.JobResult {
	i, err := s.instance(ctx, strings.TrimPrefix(job.Target, "postgres:"))
	if err != nil {
		return jobResult("failed", "The PostgreSQL instance is unavailable.")
	}
	var in databaseRequest
	if json.Unmarshal(job.Payload, &in) != nil || !databaseName(i, in.Name) || in.Owner != "" && !identifier(in.Owner) {
		return jobResult("failed", "Check database fields.")
	}
	conn, err := s.mutationConn(ctx, i, "")
	if err != nil {
		return jobResult("failed", "The operator could not verify the PostgreSQL cluster identity.")
	}
	defer closeConnection(conn)
	read := func() (Database, error) {
		return scanDatabase(conn.QueryRow(ctx, databaseFacts+" WHERE datname=$1", in.Name), i)
	}
	switch job.Operation {
	case "postgres.database-create":
		statement := "CREATE DATABASE " + quote(in.Name)
		if in.Owner != "" {
			statement += " OWNER " + quote(in.Owner)
		}
		if _, err = conn.Exec(ctx, statement); err != nil {
			return databaseJobError(err)
		}
		d, err := read()
		if err != nil || d.Protected {
			return jobResult("needs_review", "Database creation was acknowledged but the new identity could not be saved.")
		}
		if _, err = s.db.ExecContext(ctx, "INSERT INTO postgres_databases(instance_id,name,oid,owner) VALUES(?,?,?,?)", i.ID, d.Name, d.oid, d.Owner); err != nil {
			return jobResult("needs_review", "Database exists but management ownership could not be saved.")
		}
		return jobResult("succeeded", "Database created.")
	case "postgres.database-owner":
		d, err := read()
		if in.Owner == "" || err != nil || !s.ownsDatabase(ctx, i, d) {
			return jobResult("failed", "The database owner or identity changed, or the database is outside InfraLite ownership.")
		}
		if _, err = conn.Exec(ctx, "ALTER DATABASE "+quote(d.Name)+" OWNER TO "+quote(in.Owner)); err != nil {
			return databaseJobError(err)
		}
		return s.saveOwner(ctx, i, d, in.Owner)
	case "postgres.database-drop":
		d, err := read()
		if err != nil || !s.ownsDatabase(ctx, i, d) || d.Sessions != 0 || in.ConfirmName != d.Name || !dockerID.MatchString(in.Confirmation) {
			return jobResult("failed", "Deletion requires a managed database with its original owner and no active clients.")
		}
		var consumed string
		err = s.db.QueryRowContext(ctx, "DELETE FROM postgres_drop_previews WHERE kind='database' AND token=? AND actor=? AND instance_id=? AND name=? AND oid=? AND owner=? AND expires>? RETURNING token",
			previewHash(in.Confirmation), job.Actor, i.ID, d.Name, d.oid, d.Owner, time.Now().Unix()).Scan(&consumed)
		if err != nil {
			return jobResult("failed", "Deletion preview expired or the database changed.")
		}
		fresh, err := read()
		if err != nil || fresh.Protected || fresh.oid != d.oid || fresh.Owner != d.Owner || fresh.Sessions != 0 {
			return jobResult("failed", "The database identity, owner or active clients changed after confirmation.")
		}
		if _, err = conn.Exec(ctx, "DROP DATABASE "+quote(d.Name)); err != nil {
			return databaseJobError(err)
		}
		if _, err = s.db.ExecContext(ctx, "DELETE FROM postgres_databases WHERE instance_id=? AND name=? AND oid=?", i.ID, d.Name, d.oid); err != nil {
			return jobResult("needs_review", "PostgreSQL dropped the database but management state needs review.")
		}
		return jobResult("succeeded", "Database dropped.")
	default:
		return jobResult("failed", "Unknown database operation.")
	}
}

func (s *Service) saveOwner(ctx context.Context, i Instance, d Database, owner string) platform.JobResult {
	if _, err := s.db.ExecContext(ctx, "UPDATE postgres_databases SET owner=? WHERE instance_id=? AND name=? AND oid=? AND owner=?",
		owner, i.ID, d.Name, d.oid, d.Owner); err != nil {
		return jobResult("needs_review", "PostgreSQL changed the owner but management state needs review.")
	}
	return jobResult("succeeded", "Database owner updated.")
}

func databaseJobError(err error) platform.JobResult {
	switch providerError(err) {
	case errDenied:
		return jobResult("failed", "PostgreSQL denied permission for this operation.")
	case errConflict:
		return jobResult("failed", "PostgreSQL reported a duplicate name, active clients or another conflict.")
	case errInvalid:
		return jobResult("failed", "PostgreSQL rejected one of the supplied settings.")
	default:
		return jobResult("needs_review", "PostgreSQL could not confirm the operation. Check current state before retrying.")
	}
}
