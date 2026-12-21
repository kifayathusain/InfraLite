package postgres

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// BackupSource returns credentials only to the in-process recovery worker.
// The live cluster and selected database are checked before tools are started.
type BackupSource struct {
	Host, User, Password, TLS, Database, Version string
	Port, Major                                  int
	Size                                         int64
}

func (s *Service) BackupConnection(ctx context.Context, id, database string) (BackupSource, error) {
	i, err := s.instance(ctx, id)
	if err != nil {
		return BackupSource{}, err
	}
	if !identifier(database) {
		return BackupSource{}, errInvalid
	}
	conn, err := s.mutationConn(ctx, i, database)
	if err != nil {
		return BackupSource{}, err
	}
	defer closeConnection(conn)
	var out BackupSource
	var version int
	if err = conn.QueryRow(ctx, "SELECT current_setting('server_version'), current_setting('server_version_num')::int, pg_database_size(current_database())").Scan(&out.Version, &version, &out.Size); err != nil {
		return out, providerError(err)
	}
	out.Major = version / 10000
	ep, err := s.liveEndpoint(ctx, i)
	if err != nil {
		return out, err
	}
	pw, err := s.secrets.Open(ctx, s.db, i.secret, instancePurpose(i.ID))
	if err != nil {
		return out, err
	}
	defer clear(pw)
	out.Host, out.User, out.Password, out.TLS, out.Database, out.Port = ep.Host, ep.User, string(pw), ep.TLS, database, ep.Port
	return out, nil
}

// CreateRestoreDatabase refuses existing targets and uses the registered cluster identity.
func (s *Service) CreateRestoreDatabase(ctx context.Context, id, name string) (BackupSource, error) {
	i, err := s.instance(ctx, id)
	if err != nil {
		return BackupSource{}, err
	}
	if !databaseName(i, name) {
		return BackupSource{}, errInvalid
	}
	conn, err := s.mutationConn(ctx, i, "")
	if err != nil {
		return BackupSource{}, err
	}
	defer closeConnection(conn)
	if _, err = conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()+" TEMPLATE template0"); err != nil {
		return BackupSource{}, providerError(err)
	}
	var oid uint32
	var owner string
	if err = conn.QueryRow(ctx, "SELECT oid,pg_get_userbyid(datdba) FROM pg_database WHERE datname=$1", name).Scan(&oid, &owner); err != nil {
		return BackupSource{}, err
	}
	if _, err = s.db.ExecContext(ctx, "INSERT INTO postgres_databases(instance_id,name,oid,owner) VALUES(?,?,?,?)", id, name, oid, owner); err != nil {
		return BackupSource{}, fmt.Errorf("record restored database %s: %w", strconv.FormatUint(uint64(oid), 10), err)
	}
	return s.BackupConnection(ctx, id, name)
}

func (s *Service) RestoreMaintenance(ctx context.Context, id string) (BackupSource, error) {
	i, err := s.instance(ctx, id)
	if err != nil {
		return BackupSource{}, err
	}
	return s.BackupConnection(ctx, id, i.Maintenance)
}
