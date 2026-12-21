package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/xdg-go/scram"
)

type Role struct {
	Name          string   `json:"name"`
	Login         bool     `json:"login"`
	Protected     bool     `json:"protected"`
	Managed       bool     `json:"managed"`
	SavedPassword bool     `json:"savedPassword"`
	Inherits      []string `json:"inherits"`
	Members       []string `json:"members"`
	oid           uint32
	secret        string
}

type roleRequest struct {
	Action       string `json:"action"`
	Name         string `json:"name"`
	Login        bool   `json:"login,omitempty"`
	Member       string `json:"member,omitempty"`
	Confirmation string `json:"confirmation,omitempty"`
	ConfirmName  string `json:"confirmName,omitempty"`
}

const roleFacts = `SELECT r.rolname,r.rolcanlogin,
	(r.rolsuper OR r.rolcreatedb OR r.rolcreaterole OR r.rolreplication OR r.rolbypassrls OR r.rolname=current_user OR left(r.rolname,3)='pg_'),r.oid,
	ARRAY(SELECT p.rolname::text FROM pg_auth_members m JOIN pg_roles p ON p.oid=m.roleid WHERE m.member=r.oid ORDER BY p.rolname LIMIT 200),
	ARRAY(SELECT p.rolname::text FROM pg_auth_members m JOIN pg_roles p ON p.oid=m.member WHERE m.roleid=r.oid ORDER BY p.rolname LIMIT 200)
	FROM pg_roles r`

func roleName(name string) bool {
	return identifier(name) && name != "postgres" && name != "PUBLIC" && !strings.HasPrefix(strings.ToLower(name), "pg_")
}

func rolePurpose(i Instance, name string) string { return "postgres/role/" + i.ID + "/" + name }

func scanRole(row scanner) (Role, error) {
	var role Role
	err := row.Scan(&role.Name, &role.Login, &role.Protected, &role.oid, &role.Inherits, &role.Members)
	return role, err
}

func (s *Service) roleManaged(ctx context.Context, i Instance, role Role) Role {
	if !role.Protected && s.db.QueryRowContext(ctx, "SELECT COALESCE(secret_id,'') FROM postgres_roles WHERE instance_id=? AND name=? AND oid=?", i.ID, role.Name, role.oid).Scan(&role.secret) == nil {
		role.Managed = true
		role.SavedPassword = role.secret != ""
	}
	return role
}

func (s *Service) roleRoutes(r chi.Router) {
	r.Get("/instances/{id}/roles", s.roles)
	r.Get("/instances/{id}/roles/impact", s.roleImpact)
	r.Post("/instances/{id}/roles", s.queueRole)
	r.Post("/instances/{id}/roles/drop-preview", s.previewRoleDrop)
	r.Get("/instances/{id}/access", s.access)
	r.Post("/instances/{id}/grants", s.queueGrant)
}

func (s *Service) roles(w http.ResponseWriter, r *http.Request) {
	ctx, stop := context.WithTimeout(r.Context(), 9*time.Second)
	defer stop()
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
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
	cursor := r.URL.Query().Get("cursor")
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, err = strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > 200 {
			replyError(w, r, errInvalid)
			return
		}
	}
	if cursor != "" && !identifier(cursor) {
		replyError(w, r, errInvalid)
		return
	}
	rows, err := conn.Query(ctx, roleFacts+" WHERE r.rolname>$1 ORDER BY r.rolname LIMIT $2", cursor, limit+1)
	if err != nil {
		replyError(w, r, providerError(err))
		return
	}
	items := []Role{}
	for rows.Next() {
		role, err := scanRole(rows)
		if err != nil {
			rows.Close()
			replyError(w, r, providerError(err))
			return
		}
		items = append(items, s.roleManaged(ctx, i, role))
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		replyError(w, r, providerError(err))
		return
	}
	next := ""
	if len(items) > limit {
		items = items[:limit]
		next = items[len(items)-1].Name
	}
	platform.JSON(w, 200, map[string]any{"items": items, "nextCursor": next})
}

func (s *Service) queueRole(w http.ResponseWriter, r *http.Request) {
	var in roleRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	i, err := s.instance(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	if i.identity == "" {
		replyError(w, r, errDenied)
		return
	}
	if !validRoleRequest(in) {
		replyError(w, r, errInvalid)
		return
	}
	platform.Queue(w, r, s.jobs, "postgres.role", "postgres:"+i.ID, in)
}

func validRoleRequest(in roleRequest) bool {
	if !roleName(in.Name) {
		return false
	}
	switch in.Action {
	case "create", "login", "rotate":
		return true
	case "add-member", "remove-member":
		return roleName(in.Member) && in.Member != in.Name
	case "drop":
		return in.ConfirmName == in.Name && dockerID.MatchString(in.Confirmation)
	default:
		return false
	}
}

type dependency struct {
	Database string `json:"database"`
	Kind     string `json:"kind"`
	Objects  int    `json:"objects"`
}

type impact struct {
	Role         Role         `json:"role"`
	Dependencies []dependency `json:"dependencies"`
	Sessions     int          `json:"sessions"`
}

func (a impact) blocked() bool {
	return len(a.Dependencies) > 0 || a.Sessions > 0 || len(a.Role.Inherits) > 0 || len(a.Role.Members) > 0
}

func roleDependencies(ctx context.Context, conn *pgx.Conn, role Role) (impact, error) {
	a := impact{Role: role, Dependencies: []dependency{}}
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM pg_stat_activity WHERE usesysid=$1", role.oid).Scan(&a.Sessions); err != nil {
		return a, providerError(err)
	}
	rows, err := conn.Query(ctx, `SELECT COALESCE(d.datname::text,'Cluster-wide'),s.deptype::text,count(*)
		FROM pg_shdepend s LEFT JOIN pg_database d ON d.oid=s.dbid
		WHERE s.refclassid='pg_authid'::regclass AND s.refobjid=$1
		GROUP BY 1,2 ORDER BY 1,2 LIMIT 200`, role.oid)
	if err != nil {
		return a, providerError(err)
	}
	defer rows.Close()
	for rows.Next() {
		var entry dependency
		if err = rows.Scan(&entry.Database, &entry.Kind, &entry.Objects); err != nil {
			return a, providerError(err)
		}
		a.Dependencies = append(a.Dependencies, entry)
	}
	if rows.Err() != nil {
		return a, providerError(rows.Err())
	}
	return a, nil
}

func (s *Service) roleImpact(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 9*time.Second)
	defer done()
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	name := r.URL.Query().Get("name")
	if !identifier(name) {
		replyError(w, r, errInvalid)
		return
	}
	conn, err := s.open(ctx, i, "")
	if err != nil {
		replyError(w, r, err)
		return
	}
	defer closeConnection(conn)
	role, err := scanRole(conn.QueryRow(ctx, roleFacts+" WHERE r.rolname=$1", name))
	if err != nil {
		replyError(w, r, roleLookupError(err))
		return
	}
	deps, err := roleDependencies(ctx, conn, s.roleManaged(ctx, i, role))
	if err != nil {
		replyError(w, r, err)
		return
	}
	platform.JSON(w, 200, deps)
}

func roleLookupError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return sql.ErrNoRows
	}
	return providerError(err)
}

func (s *Service) previewRoleDrop(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 9*time.Second)
	defer done()
	var in roleRequest
	if !platform.Decode(w, r, &in) {
		return
	}
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	if !roleName(in.Name) {
		replyError(w, r, errInvalid)
		return
	}
	conn, err := s.mutationConn(ctx, i, "")
	if err != nil {
		replyError(w, r, err)
		return
	}
	defer closeConnection(conn)
	role, err := scanRole(conn.QueryRow(ctx, roleFacts+" WHERE r.rolname=$1", in.Name))
	role = s.roleManaged(ctx, i, role)
	if err != nil || !role.Managed {
		replyError(w, r, errConflict)
		return
	}
	a, err := roleDependencies(ctx, conn, role)
	if err != nil {
		replyError(w, r, err)
		return
	}
	token := ""
	if !a.blocked() {
		now := time.Now()
		token = platform.RandomToken()
		if _, err = s.db.ExecContext(ctx, "DELETE FROM postgres_drop_previews WHERE expires<=?", now.Unix()); err != nil {
			replyError(w, r, err)
			return
		}
		if _, err = s.db.ExecContext(ctx, "INSERT INTO postgres_drop_previews(token,actor,instance_id,name,oid,owner,expires,kind) VALUES(?,?,?,?,?, '',?, 'role')",
			previewHash(token), platform.Actor(ctx), i.ID, role.Name, role.oid, now.Add(3*time.Minute).Unix()); err != nil {
			replyError(w, r, err)
			return
		}
	}
	platform.JSON(w, 200, map[string]any{"impact": a, "confirmation": token})
}

func postgresVerifier(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	client, err := scram.SHA256.NewClient("postgres", password, "")
	if err != nil {
		return "", err
	}
	stored := client.GetStoredCredentials(scram.KeyFactors{Salt: string(salt), Iters: 4096})
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", stored.Iters, base64.StdEncoding.EncodeToString(salt),
		base64.StdEncoding.EncodeToString(stored.StoredKey), base64.StdEncoding.EncodeToString(stored.ServerKey)), nil
}

func (s *Service) prepareRoleSecret(ctx context.Context, i Instance, name string) (verifier, secretID string, err error) {
	password := platform.RandomToken()
	verifier, err = postgresVerifier(password)
	if err != nil {
		return "", "", err
	}
	sealed, err := s.secrets.Seal(rolePurpose(i, name), []byte(password))
	if err != nil {
		return "", "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	if err = sealed.Insert(ctx, tx); err != nil {
		return "", "", err
	}
	return verifier, sealed.ID, tx.Commit()
}

func (s *Service) executeRole(ctx context.Context, job platform.Job) platform.JobResult {
	var in roleRequest
	if json.Unmarshal(job.Payload, &in) != nil || !validRoleRequest(in) {
		return jobResult("failed", "Check role fields.")
	}
	i, err := s.instance(ctx, strings.TrimPrefix(job.Target, "postgres:"))
	if err != nil {
		return jobResult("failed", "The PostgreSQL instance is unavailable.")
	}
	conn, err := s.mutationConn(ctx, i, "")
	if err != nil {
		return jobResult("failed", "The operator could not verify the PostgreSQL cluster identity.")
	}
	defer closeConnection(conn)
	read := func(name string) (Role, error) {
		role, err := scanRole(conn.QueryRow(ctx, roleFacts+" WHERE r.rolname=$1", name))
		return s.roleManaged(ctx, i, role), err
	}
	if in.Action == "create" {
		if _, err = read(in.Name); !errors.Is(err, pgx.ErrNoRows) {
			return jobResult("failed", "The role already exists or its name could not be checked.")
		}
		suffix, secret := " NOLOGIN", ""
		if in.Login {
			verifier, id, err := s.prepareRoleSecret(ctx, i, in.Name)
			if err != nil {
				return jobResult("failed", "Could not protect a generated role credential.")
			}
			secret = id
			suffix = " LOGIN PASSWORD '" + verifier + "'"
		}
		// PostgreSQL receives only a stored verifier. Its alphabet contains no SQL delimiters.
		if _, err = conn.Exec(ctx, "CREATE ROLE "+quote(in.Name)+" NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS"+suffix); err != nil {
			return databaseJobError(err)
		}
		r, err := read(in.Name)
		if err != nil {
			return jobResult("needs_review", "The role was created but its identity could not be confirmed.")
		}
		if _, err = s.db.ExecContext(ctx, "INSERT INTO postgres_roles(instance_id,name,oid,secret_id) VALUES(?,?,?,NULLIF(?,''))", i.ID, r.Name, r.oid, secret); err != nil {
			return jobResult("needs_review", "The role was created but management state could not be saved.")
		}
		return jobResult("succeeded", "Role created.")
	}
	role, err := read(in.Name)
	if err != nil || !role.Managed {
		return jobResult("failed", "Only roles owned by InfraLite with a matching PostgreSQL identity can change.")
	}
	switch in.Action {
	case "login", "rotate":
		statement := "ALTER ROLE " + quote(role.Name)
		newSecret := ""
		if in.Action == "rotate" && !role.Login {
			return jobResult("failed", "Enable login before rotating this password.")
		}
		if in.Action == "login" {
			if in.Login {
				statement += " LOGIN"
			} else {
				statement += " NOLOGIN"
			}
		}
		if in.Action == "rotate" || in.Login && !role.SavedPassword {
			verifier, id, err := s.prepareRoleSecret(ctx, i, role.Name)
			if err != nil {
				return jobResult("failed", "Could not protect a generated role credential.")
			}
			statement += " PASSWORD '" + verifier + "'"
			newSecret = id
		}
		if _, err = conn.Exec(ctx, statement); err != nil {
			return databaseJobError(err)
		}
		if newSecret != "" {
			if err = s.replaceRoleSecret(ctx, i, role, newSecret); err != nil {
				return jobResult("needs_review", "PostgreSQL changed the password but credential state needs review.")
			}
		}
		return jobResult("succeeded", "Role login settings updated.")
	case "add-member", "remove-member":
		member, err := read(in.Member)
		if err != nil || role.Login || !member.Managed {
			return jobResult("failed", "Select a managed group and a distinct managed member.")
		}
		statement := "GRANT " + quote(role.Name) + " TO " + quote(member.Name)
		if in.Action == "add-member" {
			var inherited bool
			err = conn.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles p WHERE p.oid<>$1 AND pg_has_role($1,p.oid,'MEMBER')
				AND (p.rolsuper OR p.rolcreatedb OR p.rolcreaterole OR p.rolreplication OR p.rolbypassrls OR left(p.rolname,3)='pg_'))`, role.oid).Scan(&inherited)
			if err != nil || inherited {
				return jobResult("failed", "The group inherits protected PostgreSQL privileges.")
			}
		} else {
			statement = "REVOKE " + quote(role.Name) + " FROM " + quote(member.Name)
		}
		if _, err = conn.Exec(ctx, statement); err != nil {
			return databaseJobError(err)
		}
		return jobResult("succeeded", "Group membership updated.")
	case "drop":
		a, err := roleDependencies(ctx, conn, role)
		if err != nil || a.blocked() {
			return jobResult("failed", "Role deletion is blocked by members, grants, owned objects or active clients.")
		}
		var consumed string
		err = s.db.QueryRowContext(ctx, "DELETE FROM postgres_drop_previews WHERE kind='role' AND token=? AND actor=? AND instance_id=? AND name=? AND oid=? AND expires>? RETURNING token",
			previewHash(in.Confirmation), job.Actor, i.ID, role.Name, role.oid, time.Now().Unix()).Scan(&consumed)
		if err != nil {
			return jobResult("failed", "Role deletion preview expired or changed.")
		}
		fresh, err := read(role.Name)
		if err != nil || !fresh.Managed || fresh.oid != role.oid {
			return jobResult("failed", "The role identity changed.")
		}
		impact, err := roleDependencies(ctx, conn, fresh)
		if err != nil || impact.blocked() {
			return jobResult("failed", "Role dependencies or active clients changed.")
		}
		if _, err = conn.Exec(ctx, "DROP ROLE "+quote(role.Name)); err != nil {
			return databaseJobError(err)
		}
		if _, err = s.db.ExecContext(ctx, "DELETE FROM postgres_roles WHERE instance_id=? AND oid=? AND name=?", i.ID, role.oid, role.Name); err != nil {
			return jobResult("needs_review", "PostgreSQL dropped the role but management state needs review.")
		}
		if role.secret != "" {
			_, _ = s.db.ExecContext(ctx, "DELETE FROM secrets WHERE id=?", role.secret)
		}
		return jobResult("succeeded", "Role dropped.")
	}
	return jobResult("failed", "Unknown role operation.")
}

func (s *Service) replaceRoleSecret(ctx context.Context, i Instance, role Role, newSecret string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE postgres_roles SET secret_id=? WHERE instance_id=? AND name=? AND oid=? AND COALESCE(secret_id,'')=?",
		newSecret, i.ID, role.Name, role.oid, role.secret)
	if err != nil {
		return err
	}
	if changed, _ := result.RowsAffected(); changed != 1 {
		return errConflict
	}
	if role.secret != "" {
		if _, err = tx.ExecContext(ctx, "DELETE FROM secrets WHERE id=?", role.secret); err != nil {
			return err
		}
	}
	return tx.Commit()
}
