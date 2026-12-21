package platform

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

const totpPurpose = "auth/totp/administrator"

var errFactor = errors.New("invalid or replayed verification code")

// RFC 6238 TOTP (SHA-1, six digits, 30-second step), with one step of skew.
func totpCode(secret []byte, step int64) string {
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], uint64(step))
	mac := hmac.New(sha1.New, secret)
	mac.Write(counter[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 15
	value := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", value%1000000)
}
func totpStep(secret []byte, now time.Time, code string) (int64, bool) {
	if len(code) != 6 {
		return 0, false
	}
	step := now.Unix() / 30
	for _, candidate := range []int64{step, step - 1, step + 1} {
		if candidate >= 0 && hmac.Equal([]byte(totpCode(secret, candidate)), []byte(code)) {
			return candidate, true
		}
	}
	return 0, false
}

type factorProof struct {
	secretID string
	step     int64
	recovery []byte
}

func (a *Auth) factor(ctx context.Context, code string) (factorProof, error) {
	var id string
	err := a.db.QueryRowContext(ctx, "SELECT secret_id FROM administrator_totp WHERE user_id=? AND enabled=1", Administrator).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return factorProof{}, nil
	}
	if err != nil {
		return factorProof{}, err
	}
	code = strings.TrimSpace(code)
	if len(code) == 32 {
		if _, err := hex.DecodeString(code); err == nil {
			hash := sha256.Sum256([]byte(strings.ToLower(code)))
			return factorProof{secretID: id, recovery: hash[:]}, nil
		}
	}
	if len(code) != 6 {
		return factorProof{}, errFactor
	}
	secret, err := a.secrets.Open(ctx, a.db, id, totpPurpose)
	if err != nil {
		return factorProof{}, err
	}
	defer clear(secret)
	step, ok := totpStep(secret, a.clock(), code)
	if !ok {
		return factorProof{}, errFactor
	}
	return factorProof{secretID: id, step: step}, nil
}

// Consume the proof in the same transaction that creates the authenticated
// session or disables TOTP. A changed enrollment always invalidates old proof.
func consumeFactor(ctx context.Context, tx *sql.Tx, p factorProof) error {
	var current string
	err := tx.QueryRowContext(ctx, "SELECT secret_id FROM administrator_totp WHERE user_id=? AND enabled=1", Administrator).Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		if p.secretID == "" {
			return nil
		}
		return errFactor
	}
	if err != nil {
		return err
	}
	if current != p.secretID {
		return errFactor
	}
	var result sql.Result
	if len(p.recovery) > 0 {
		result, err = tx.ExecContext(ctx, "DELETE FROM recovery_codes WHERE user_id=? AND code_hash=?", Administrator, p.recovery)
	} else {
		result, err = tx.ExecContext(ctx, "UPDATE administrator_totp SET last_step=? WHERE user_id=? AND secret_id=? AND last_step<?", p.step, Administrator, current, p.step)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errFactor
	}
	return nil
}
func (a *Auth) SecuritySecrets(s Secrets) { a.secrets = s }
func (a *Auth) securityRoutes(r chi.Router) {
	r.Get("/security", a.securityStatus)
	r.Post("/security/totp/begin", a.beginTOTP)
	r.Post("/security/totp/confirm", a.confirmTOTP)
	r.Post("/security/totp/disable", a.disableTOTP)
	r.Post("/security/sessions/revoke", a.revokeOthers)
}
func (a *Auth) securityStatus(w http.ResponseWriter, r *http.Request) {
	var enabled, codes, sessions int
	ctx := r.Context()
	now := a.clock().Unix()
	if err := a.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM administrator_totp WHERE enabled=1), (SELECT count(*) FROM recovery_codes), (SELECT count(*) FROM sessions WHERE expires>? AND idle_until>?)", now, now).Scan(&enabled, &codes, &sessions); err != nil {
		a.fail(w, r, err)
		return
	}
	_, keyErr := a.secrets.aead()
	JSON(w, 200, map[string]any{"totpEnabled": enabled == 1, "enrollmentAvailable": keyErr == nil, "recoveryCodesRemaining": codes, "activeSessions": sessions})
}

type factorInput struct {
	Password string `json:"password"`
	Code     string `json:"code,omitempty"`
}

func (a *Auth) beginTOTP(w http.ResponseWriter, r *http.Request) {
	var in factorInput
	if !Decode(w, r, &in) || !a.Reauthenticate(w, r, in.Password) {
		return
	}
	var raw [20]byte
	if _, err := rand.Read(raw[:]); err != nil {
		a.fail(w, r, err)
		return
	}
	defer clear(raw[:])
	sealed, err := a.secrets.Seal(totpPurpose, raw[:])
	if err != nil {
		Problem(w, r, 503, "key_unavailable", "Configure the master key before enrolling TOTP.")
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	var old string
	var enabled bool
	err = tx.QueryRowContext(ctx, "SELECT secret_id,enabled FROM administrator_totp WHERE user_id=?", Administrator).Scan(&old, &enabled)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		a.fail(w, r, err)
		return
	}
	if enabled {
		Problem(w, r, 409, "totp_enabled", "Disable the existing factor before enrolling a new one.")
		return
	}
	if err = sealed.Insert(ctx, tx); err != nil {
		a.fail(w, r, err)
		return
	}
	until := a.clock().Add(5 * time.Minute)
	current := sha256.Sum256([]byte(a.requestToken(r)))
	if _, err = tx.ExecContext(ctx, "INSERT INTO administrator_totp(user_id,secret_id,pending_until,pending_session) VALUES(?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET secret_id=excluded.secret_id,pending_until=excluded.pending_until,pending_session=excluded.pending_session,last_step=-1", Administrator, sealed.ID, until.Unix(), current[:]); err != nil {
		a.fail(w, r, err)
		return
	}
	if old != "" {
		if _, err = tx.ExecContext(ctx, "DELETE FROM secrets WHERE id=?", old); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	if err = Audit(ctx, tx, Administrator, "totp.begin", Administrator, "succeeded", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		a.fail(w, r, err)
		return
	}
	JSON(w, 200, map[string]any{"secret": base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw[:]), "expiresAt": until.UTC()})
}
func (a *Auth) confirmTOTP(w http.ResponseWriter, r *http.Request) {
	var in factorInput
	if !Decode(w, r, &in) || !a.Reauthenticate(w, r, in.Password) {
		return
	}
	ctx := r.Context()
	var id string
	var until int64
	var owner []byte
	err := a.db.QueryRowContext(ctx, "SELECT secret_id,pending_until,pending_session FROM administrator_totp WHERE user_id=? AND enabled=0", Administrator).Scan(&id, &until, &owner)
	current := sha256.Sum256([]byte(a.requestToken(r)))
	if errors.Is(err, sql.ErrNoRows) || err == nil && (until <= a.clock().Unix() || !hmac.Equal(owner, current[:])) {
		Problem(w, r, 409, "enrollment_expired", "Start enrollment again.")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	secret, err := a.secrets.Open(ctx, a.db, id, totpPurpose)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer clear(secret)
	step, ok := totpStep(secret, a.clock(), strings.TrimSpace(in.Code))
	if !ok {
		Problem(w, r, 422, "invalid_factor", "The verification code is incorrect.")
		return
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, "UPDATE administrator_totp SET enabled=1,last_step=?,pending_until=0,pending_session=x'' WHERE user_id=? AND secret_id=? AND enabled=0 AND pending_until>? AND pending_session=?", step, Administrator, id, a.clock().Unix(), current[:])
	if err != nil {
		a.fail(w, r, err)
		return
	}
	n, err := result.RowsAffected()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if n != 1 {
		Problem(w, r, 409, "enrollment_expired", "Start enrollment again.")
		return
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM recovery_codes WHERE user_id=?", Administrator); err != nil {
		a.fail(w, r, err)
		return
	}
	codes := make([]string, 8)
	for i := range codes {
		codes[i] = RandomToken()[:32]
		hash := sha256.Sum256([]byte(codes[i]))
		if _, err = tx.ExecContext(ctx, "INSERT INTO recovery_codes VALUES(?,?)", Administrator, hash[:]); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash<>?", current[:]); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = Audit(ctx, tx, Administrator, "totp.enable", Administrator, "succeeded", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		a.fail(w, r, err)
		return
	}
	JSON(w, 200, map[string]any{"recoveryCodes": codes})
}
func (a *Auth) disableTOTP(w http.ResponseWriter, r *http.Request) {
	var in factorInput
	if !Decode(w, r, &in) || !a.Reauthenticate(w, r, in.Password) {
		return
	}
	ctx := r.Context()
	proof, err := a.factor(ctx, in.Code)
	if errors.Is(err, errFactor) || err == nil && proof.secretID == "" {
		Problem(w, r, 422, "invalid_factor", "Enter a valid verification or recovery code.")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	if err = consumeFactor(ctx, tx, proof); errors.Is(err, errFactor) {
		Problem(w, r, 422, "invalid_factor", "Enter a valid unused code.")
		return
	} else if err != nil {
		a.fail(w, r, err)
		return
	}
	for _, query := range []string{"DELETE FROM recovery_codes WHERE user_id=?", "DELETE FROM administrator_totp WHERE user_id=?"} {
		if _, err = tx.ExecContext(ctx, query, Administrator); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM secrets WHERE id=?", proof.secretID); err != nil {
		a.fail(w, r, err)
		return
	}
	current := sha256.Sum256([]byte(a.requestToken(r)))
	if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash<>?", current[:]); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = Audit(ctx, tx, Administrator, "totp.disable", Administrator, "succeeded", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(204)
}
func (a *Auth) revokeOthers(w http.ResponseWriter, r *http.Request) {
	var in factorInput
	if !Decode(w, r, &in) || !a.Reauthenticate(w, r, in.Password) {
		return
	}
	ctx := r.Context()
	current := sha256.Sum256([]byte(a.requestToken(r)))
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash<>?", current[:]); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = Audit(ctx, tx, Administrator, "sessions.revoke", Administrator, "succeeded", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
		a.fail(w, r, err)
		return
	}
	if err = tx.Commit(); err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(204)
}
