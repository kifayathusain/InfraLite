package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/kifayathusain/InfraLite/internal/platform"
)

type grantRequest struct {
	Role     string   `json:"role"`
	Database string   `json:"database"`
	Schema   string   `json:"schema"`
	Preset   string   `json:"preset"`
	Revoke   bool     `json:"revoke,omitempty"`
	Creators []string `json:"creators,omitempty"`
}

type preset struct{ tables, sequences, schema string }

func grantPreset(name string) (preset, bool) {
	switch name {
	case "app":
		return preset{"SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT", "USAGE"}, true
	case "read-only", "backup":
		return preset{"SELECT", "SELECT", "USAGE"}, true
	case "migration":
		return preset{"SELECT, INSERT, UPDATE, DELETE", "USAGE, SELECT, UPDATE", "USAGE, CREATE"}, true
	default:
		return preset{}, false
	}
}

func userSchema(name string) bool {
	return identifier(name) && !strings.HasPrefix(strings.ToLower(name), "pg_") && name != "information_schema"
}

func validGrant(in grantRequest, i Instance) bool {
	if !roleName(in.Role) || !databaseName(i, in.Database) || len(in.Creators) > 30 {
		return false
	}
	if in.Preset == "owner" {
		return !in.Revoke && len(in.Creators) == 0
	}
	if _, ok := grantPreset(in.Preset); !ok || !userSchema(in.Schema) {
		return false
	}
	for _, name := range in.Creators {
		if !identifier(name) {
			return false
		}
	}
	return true
}

func (s *Service) queueGrant(w http.ResponseWriter, r *http.Request) {
	var in grantRequest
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
	if !validGrant(in, i) {
		replyError(w, r, errInvalid)
		return
	}
	platform.Queue(w, r, s.jobs, "postgres.grant", "postgres:"+i.ID, in)
}

func schemaCreators(ctx context.Context, tx pgx.Tx, schema, owner string, extra []string) ([]string, error) {
	rows, err := tx.Query(ctx, `SELECT DISTINCT pg_get_userbyid(c.relowner) FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE n.nspname=$1 AND c.relkind IN ('r','p','v','m','f','S') ORDER BY 1 LIMIT 31`, schema)
	if err != nil {
		return nil, err
	}
	creators := append([]string{owner}, extra...)
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		creators = append(creators, name)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	slices.Sort(creators)
	creators = slices.Compact(creators)
	if len(creators) > 30 {
		return nil, errInvalid
	}
	for _, name := range creators {
		if !identifier(name) {
			return nil, errInvalid
		}
	}
	return creators, nil
}

func (s *Service) executeGrant(ctx context.Context, job platform.Job) platform.JobResult {
	i, err := s.instance(ctx, strings.TrimPrefix(job.Target, "postgres:"))
	if err != nil {
		return jobResult("failed", "The PostgreSQL instance is unavailable.")
	}
	var in grantRequest
	if json.Unmarshal(job.Payload, &in) != nil || !validGrant(in, i) {
		return jobResult("failed", "Check the role, database, schema and preset.")
	}
	maintenance, err := s.mutationConn(ctx, i, "")
	if err != nil {
		return jobResult("failed", "The operator could not verify the PostgreSQL cluster identity.")
	}
	defer closeConnection(maintenance)
	d, err := scanDatabase(maintenance.QueryRow(ctx, databaseFacts+" WHERE datname=$1", in.Database), i)
	if err != nil || !s.ownsDatabase(ctx, i, d) {
		return jobResult("failed", "The database changed identity or is outside InfraLite ownership.")
	}
	role, err := scanRole(maintenance.QueryRow(ctx, roleFacts+" WHERE r.rolname=$1", in.Role))
	role = s.roleManaged(ctx, i, role)
	if err != nil || !role.Managed {
		return jobResult("failed", "Select a managed role with a verified PostgreSQL identity.")
	}
	if in.Preset == "owner" {
		if _, err = maintenance.Exec(ctx, "ALTER DATABASE "+quote(d.Name)+" OWNER TO "+quote(role.Name)); err != nil {
			return databaseJobError(err)
		}
		return s.saveOwner(ctx, i, d, role.Name)
	}
	if role.Name == d.Owner {
		return jobResult("failed", "The database owner already has ownership privileges.")
	}
	var priorSchema, priorPreset, raw string
	err = s.db.QueryRowContext(ctx, "SELECT schema_name,preset,creators FROM postgres_grants WHERE instance_id=? AND database_oid=? AND role_oid=?",
		i.ID, d.oid, role.oid).Scan(&priorSchema, &priorPreset, &raw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return jobResult("failed", "Could not verify the saved grant scope.")
	}
	if in.Revoke && err != nil || err == nil && (priorSchema != in.Schema || priorPreset != in.Preset) {
		return jobResult("failed", "Select the recorded role, schema and preset. Revoke an old preset before changing its scope.")
	}
	var priorCreators []string
	if raw != "" && json.Unmarshal([]byte(raw), &priorCreators) != nil {
		return jobResult("failed", "Could not read the recorded creator roles.")
	}
	incomplete := false
	active, err := s.mutationConnWithNotices(ctx, i, d.Name, func(_ *pgconn.PgConn, notice *pgconn.Notice) {
		if notice.Code == "01007" || notice.Code == "01006" {
			incomplete = true
		}
	})
	if err != nil {
		return jobResult("failed", "Could not open the selected database on the verified cluster.")
	}
	defer closeConnection(active)
	var actualOID uint32
	var actualOwner string
	if err = active.QueryRow(ctx, "SELECT oid,pg_get_userbyid(datdba) FROM pg_database WHERE datname=current_database()").Scan(&actualOID, &actualOwner); err != nil || actualOID != d.oid || actualOwner != d.Owner {
		return jobResult("failed", "Database identity or ownership changed before applying grants.")
	}
	tx, err := active.Begin(ctx)
	if err != nil {
		return databaseJobError(err)
	}
	defer func() {
		finish, done := context.WithTimeout(context.Background(), 2*time.Second)
		defer done()
		_ = tx.Rollback(finish)
	}()
	var schemaExists bool
	if err = tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname=$1)", in.Schema).Scan(&schemaExists); err != nil || !schemaExists {
		return jobResult("failed", "The target schema is unavailable.")
	}
	creators := priorCreators
	if !in.Revoke {
		creators, err = schemaCreators(ctx, tx, in.Schema, d.Owner, append(in.Creators, priorCreators...))
		if errors.Is(err, errInvalid) {
			return jobResult("failed", "Check the creator roles and their maximum scope.")
		}
		if err != nil {
			return databaseJobError(err)
		}
	}
	p, _ := grantPreset(in.Preset)
	if err = applyPreset(ctx, tx, d.Name, in.Schema, role.Name, creators, p, in.Revoke); err != nil {
		return databaseJobError(err)
	}
	if incomplete {
		return databaseJobError(errDenied)
	}
	if err = tx.Commit(ctx); err != nil {
		return databaseJobError(err)
	}
	if in.Revoke {
		_, err = s.db.ExecContext(ctx, "DELETE FROM postgres_grants WHERE instance_id=? AND database_oid=? AND role_oid=?", i.ID, d.oid, role.oid)
	} else {
		value, _ := json.Marshal(creators)
		_, err = s.db.ExecContext(ctx, `INSERT INTO postgres_grants(instance_id,database_oid,role_oid,schema_name,preset,creators) VALUES(?,?,?,?,?,?)
			ON CONFLICT(instance_id,database_oid,role_oid) DO UPDATE SET creators=excluded.creators`, i.ID, d.oid, role.oid, in.Schema, in.Preset, string(value))
	}
	if err != nil {
		return jobResult("needs_review", "PostgreSQL committed the grants but management state was not saved.")
	}
	return jobResult("succeeded", "Database and schema privileges updated.")
}

func applyPreset(ctx context.Context, tx pgx.Tx, database, schema, role string, creators []string, p preset, revoke bool) error {
	schema, role = quote(schema), quote(role)
	prefix, suffix := "GRANT ", " TO "+role
	if revoke {
		prefix, suffix = "REVOKE ", " FROM "+role
	}
	statements := []string{
		prefix + "CONNECT ON DATABASE " + quote(database) + suffix,
		prefix + p.schema + " ON SCHEMA " + schema + suffix,
		prefix + p.tables + " ON ALL TABLES IN SCHEMA " + schema + suffix,
		prefix + p.sequences + " ON ALL SEQUENCES IN SCHEMA " + schema + suffix,
	}
	for _, creator := range creators {
		if !identifier(creator) {
			return errInvalid
		}
		defaults := "ALTER DEFAULT PRIVILEGES FOR ROLE " + quote(creator) + " IN SCHEMA " + schema + " " + prefix
		statements = append(statements, defaults+p.tables+" ON TABLES"+suffix, defaults+p.sequences+" ON SEQUENCES"+suffix)
	}
	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

type accessView struct {
	PublicDatabase   []string `json:"publicDatabase"`
	PublicSchema     []string `json:"publicSchema"`
	PublicObjects    []string `json:"publicObjects"`
	Inherited        []string `json:"inherited"`
	ConnectDatabases []string `json:"connectDatabases"`
	Preset           string   `json:"preset,omitempty"`
	Schema           string   `json:"schema,omitempty"`
	Creators         []string `json:"creators"`
	RoleCanConnect   bool     `json:"roleCanConnect"`
	RoleSchemaUsage  bool     `json:"roleSchemaUsage"`
	RoleSchemaCreate bool     `json:"roleSchemaCreate"`
}

func (s *Service) access(w http.ResponseWriter, r *http.Request) {
	ctx, done := context.WithTimeout(r.Context(), 9*time.Second)
	defer done()
	i, err := s.instance(ctx, chi.URLParam(r, "id"))
	if err != nil {
		replyError(w, r, err)
		return
	}
	q := r.URL.Query()
	database, schema, name := q.Get("database"), q.Get("schema"), q.Get("role")
	if !identifier(database) || !userSchema(schema) || !identifier(name) {
		replyError(w, r, errInvalid)
		return
	}
	conn, err := s.open(ctx, i, database)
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
	var a accessView
	var dbOID, roleOID uint32
	err = conn.QueryRow(ctx, `SELECT d.oid,r.oid,has_database_privilege(r.oid,d.oid,'CONNECT'),
		has_schema_privilege(r.oid,n.oid,'USAGE'),has_schema_privilege(r.oid,n.oid,'CREATE'),
		ARRAY(SELECT DISTINCT x.privilege_type FROM aclexplode(COALESCE(d.datacl,acldefault('d',d.datdba))) x WHERE grantee=0 ORDER BY 1),
		ARRAY(SELECT DISTINCT x.privilege_type FROM aclexplode(COALESCE(n.nspacl,acldefault('n',n.nspowner))) x WHERE grantee=0 ORDER BY 1),
		ARRAY(SELECT DISTINCT (CASE WHEN c.relkind='S' THEN 'sequence ' ELSE 'table ' END)||x.privilege_type FROM pg_class c
			CROSS JOIN LATERAL aclexplode(c.relacl) x WHERE c.relnamespace=n.oid AND x.grantee=0 AND c.relkind IN ('r','p','v','m','f','S') ORDER BY 1),
		ARRAY(SELECT p.rolname::text FROM pg_roles p WHERE p.oid<>r.oid AND pg_has_role(r.oid,p.oid,'USAGE') ORDER BY 1 LIMIT 200),
		ARRAY(SELECT db.datname::text FROM pg_database db WHERE db.datallowconn AND has_database_privilege(r.oid,db.oid,'CONNECT') ORDER BY 1 LIMIT 200)
		FROM pg_database d, pg_namespace n, pg_roles r WHERE d.datname=current_database() AND n.nspname=$1 AND r.rolname=$2`, schema, name).
		Scan(&dbOID, &roleOID, &a.RoleCanConnect, &a.RoleSchemaUsage, &a.RoleSchemaCreate, &a.PublicDatabase, &a.PublicSchema, &a.PublicObjects, &a.Inherited, &a.ConnectDatabases)
	if err != nil {
		replyError(w, r, roleLookupError(err))
		return
	}
	a.Creators = []string{}
	var raw string
	if err = s.db.QueryRowContext(ctx, "SELECT schema_name,preset,creators FROM postgres_grants WHERE instance_id=? AND database_oid=? AND role_oid=?", i.ID, dbOID, roleOID).
		Scan(&a.Schema, &a.Preset, &raw); err == nil {
		if err = json.Unmarshal([]byte(raw), &a.Creators); err != nil {
			replyError(w, r, err)
			return
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		replyError(w, r, err)
		return
	}
	platform.JSON(w, 200, a)
}
