package platform

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"errors"
	"io"
	"os"
)

var ErrKeyUnavailable = errors.New("master key unavailable or unable to open encrypted data")

type Secrets struct{ keyFile string }

func NewSecrets(path string) Secrets { return Secrets{keyFile: path} }

func InitKey(path string) error {
	var key [32]byte
	rand.Read(key[:])
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(key[:])
	return errors.Join(writeErr, f.Sync(), f.Close())
}

func (s Secrets) aead() (cipher.AEAD, error) {
	if s.keyFile == "" {
		return nil, ErrKeyUnavailable
	}
	f, err := os.Open(s.keyFile)
	if err != nil {
		return nil, ErrKeyUnavailable
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != 32 {
		return nil, ErrKeyUnavailable
	}
	var key [32]byte
	if _, err = io.ReadFull(f, key[:]); err != nil {
		return nil, ErrKeyUnavailable
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, ErrKeyUnavailable
	}
	return cipher.NewGCM(block)
}

type EncryptedSecret struct {
	ID                string
	purpose           string
	nonce, ciphertext []byte
}

func (s Secrets) Seal(purpose string, clear []byte) (EncryptedSecret, error) {
	a, err := s.aead()
	if err != nil {
		return EncryptedSecret{}, err
	}
	id := RandomToken()
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce)
	return EncryptedSecret{ID: id, purpose: purpose, nonce: nonce, ciphertext: a.Seal(nil, nonce, clear, secretAAD(id, purpose))}, nil
}
func secretAAD(id, purpose string) []byte { return []byte("infralite/v1/" + id + "/" + purpose) }
func (e EncryptedSecret) Insert(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO secrets(id,purpose,key_version,nonce,ciphertext) VALUES(?,?,1,?,?)", e.ID, e.purpose, e.nonce, e.ciphertext)
	return err
}
func (s Secrets) Open(ctx context.Context, db *sql.DB, id, purpose string) ([]byte, error) {
	var version int
	var nonce, data []byte
	if err := db.QueryRowContext(ctx, "SELECT key_version,nonce,ciphertext FROM secrets WHERE id=? AND purpose=?", id, purpose).Scan(&version, &nonce, &data); err != nil {
		return nil, err
	}
	a, err := s.aead()
	if err != nil || version != 1 || len(nonce) != a.NonceSize() {
		return nil, ErrKeyUnavailable
	}
	result, err := a.Open(nil, nonce, data, secretAAD(id, purpose))
	if err != nil {
		return nil, ErrKeyUnavailable
	}
	return result, nil
}

func (s Secrets) VerifyExisting(ctx context.Context, db *sql.DB) error {
	var id, purpose string
	err := db.QueryRowContext(ctx, "SELECT id,purpose FROM secrets LIMIT 1").Scan(&id, &purpose)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := s.Open(ctx, db, id, purpose)
	clear(data)
	return err
}

// ProtectArtifact authenticates an artifact under a purpose distinct from
// stored login credentials. The random nonce is embedded in the result.
func (s Secrets) ProtectArtifact(purpose string, plaintext []byte) ([]byte, error) {
	a, err := s.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, a.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	return a.Seal(nonce, nonce, plaintext, []byte("infralite/artifact/v1/"+purpose)), nil
}
func (s Secrets) OpenArtifact(purpose string, ciphertext []byte) ([]byte, error) {
	a, err := s.aead()
	if err != nil || len(ciphertext) < a.NonceSize()+a.Overhead() {
		return nil, ErrKeyUnavailable
	}
	result, err := a.Open(nil, ciphertext[:a.NonceSize()], ciphertext[a.NonceSize():], []byte("infralite/artifact/v1/"+purpose))
	if err != nil {
		return nil, ErrKeyUnavailable
	}
	return result, nil
}
