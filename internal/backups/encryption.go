package backups

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"github.com/kifayathusain/InfraLite/internal/platform"
	"github.com/kifayathusain/InfraLite/internal/postgres"
)

// One-shot standard AES-GCM is deliberately bounded. Larger plaintext archives
// are supported without encryption; never invent a streaming crypto format.
const maxEncryptedArtifact = 32 << 20
const encryptedFormat = "pg-custom-aesgcm-v1"
const globalsFormat = "pg-globals-sql-aesgcm-v1"

func (s *Service) Secrets(secrets platform.Secrets) { s.secrets = secrets }
func (s *Service) protect(id, path string) (string, int64, string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, "", err
	}
	plain, err := io.ReadAll(io.LimitReader(file, maxEncryptedArtifact+1))
	file.Close()
	defer clear(plain)
	if err != nil || len(plain) > maxEncryptedArtifact {
		return "", 0, "", errors.New("encrypted archive limit is 32 MiB; no backup published")
	}
	sealed, err := s.secrets.ProtectArtifact(id, plain)
	if err != nil {
		return "", 0, "", errors.New("master key required for encryption")
	}
	out, err := os.CreateTemp(s.dir, "encrypted-*.partial")
	if err != nil {
		return "", 0, "", err
	}
	_, err = out.Write(sealed)
	err = errors.Join(err, out.Sync(), out.Close())
	if err != nil {
		os.Remove(out.Name())
		return "", 0, "", err
	}
	h := sha256.Sum256(sealed)
	return out.Name(), int64(len(sealed)), hex.EncodeToString(h[:]), nil
}
func (s *Service) archivePath(b Backup, f *os.File) (string, func(), error) {
	if b.Format == "pg-custom" {
		return f.Name(), func() {}, nil
	}
	if b.Format != encryptedFormat && b.Format != globalsFormat {
		return "", nil, errors.New("unsupported backup format")
	}
	sealed, err := io.ReadAll(io.LimitReader(f, maxEncryptedArtifact+64))
	if err != nil || int64(len(sealed)) != b.Bytes {
		return "", nil, errors.New("encrypted archive size differs")
	}
	cleartext, err := s.secrets.OpenArtifact(b.ID, sealed)
	if err != nil {
		return "", nil, errors.New("encrypted artifact cannot be authenticated with the recovery key")
	}
	defer clear(cleartext)
	if b.Format == globalsFormat && !bytes.Contains(cleartext[:min(len(cleartext), 4096)], []byte("PostgreSQL database cluster dump")) {
		return "", nil, errors.New("globals export header missing")
	}
	tmp, err := os.CreateTemp(s.dir, "decrypted-*.partial")
	if err != nil {
		return "", nil, err
	}
	_, err = tmp.Write(cleartext)
	err = errors.Join(err, tmp.Close())
	cleanup := func() { _ = os.Remove(tmp.Name()) }
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return tmp.Name(), cleanup, nil
}

type globalsTools interface {
	GlobalsVersion(context.Context) (string, int, error)
	Globals(context.Context, postgres.BackupSource, io.Writer) error
}

func (CLI) GlobalsVersion(ctx context.Context) (string, int, error) {
	return clientVersion(ctx, "pg_dumpall")
}

func (CLI) Globals(ctx context.Context, s postgres.BackupSource, w io.Writer) error {
	return tool(ctx, "pg_dumpall", s, w, "--globals-only", "--no-role-passwords", "--no-password")
}

func checkGlobals(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	header, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil || !bytes.Contains(header, []byte("PostgreSQL database cluster dump")) {
		return errors.New("globals export header missing")
	}
	return nil
}
