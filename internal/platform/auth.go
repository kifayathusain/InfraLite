package platform

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/argon2"
	"golang.org/x/time/rate"
)

const Administrator = "administrator"
const (
	bootstrapTTL = 15 * time.Minute
	idleTTL      = 30 * time.Minute
	absoluteTTL  = 12 * time.Hour
)

type Auth struct {
	db                                  *sql.DB
	clock                               func() time.Time
	origin, host, cookie, bootstrapFile string
	secure                              bool
	bootstrapHash                       [32]byte
	bootstrapUntil                      time.Time
	attempts                            *rate.Limiter
	hashes                              chan struct{}
	logger                              *slog.Logger
	secrets                             Secrets
}

func NewAuth(ctx context.Context, db *sql.DB, cfg Config, clock func() time.Time, logger *slog.Logger) (*Auth, error) {
	origin, err := url.Parse(cfg.Origin)
	if err != nil {
		return nil, err
	}
	a := &Auth{db: db, clock: clock, origin: cfg.Origin, host: origin.Host, cookie: "infralite_session", secure: origin.Scheme == "https",
		bootstrapFile: filepath.Join(cfg.DataDir, "bootstrap-token"), attempts: rate.NewLimiter(rate.Every(10*time.Second), 5), hashes: make(chan struct{}, 2), logger: logger}
	if a.secure {
		a.cookie = "__Host-infralite_session"
	}
	required, err := a.setupRequired(ctx)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(a.bootstrapFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("clear old bootstrap token file: %w", err)
	}
	if required {
		token := RandomToken()
		f, err := os.OpenFile(a.bootstrapFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, fmt.Errorf("create bootstrap token file: %w", err)
		}
		_, writeErr := fmt.Fprintln(f, token)
		if err := errors.Join(writeErr, f.Close()); err != nil {
			return nil, fmt.Errorf("write bootstrap token file: %w", err)
		}
		a.bootstrapHash = sha256.Sum256([]byte(token))
		a.bootstrapUntil = clock().Add(bootstrapTTL)
		setupLogger := logger.With("tokenFile", a.bootstrapFile, "expires", a.bootstrapUntil.UTC())
		if cfg.Mode == "demo" && cfg.LogBootstrapToken {
			setupLogger = setupLogger.With("bootstrapToken", token)
		}
		setupLogger.Info("administrator setup available")
	}
	return a, nil
}

func (a *Auth) Register(r chi.Router) {
	r.With(a.trustedWrite).Post("/setup", a.setup)
	r.Get("/session", a.session)
	r.With(a.trustedWrite).Post("/session", a.login)
	r.With(a.Require).Delete("/session", a.logout)
	r.Group(func(secured chi.Router) { secured.Use(a.Require); a.securityRoutes(secured) })
}

func (a *Auth) Host(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.EqualFold(r.Host, a.host) {
			Problem(w, r, 403, "untrusted_host", "Use the configured InfraLite origin.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Auth) trustedWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Origin") != a.origin {
			Problem(w, r, 403, "untrusted_origin", "The request origin is not allowed.")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (a *Auth) Require(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		token := a.requestToken(r)
		actor, err := a.check(r.Context(), token, true)
		if errors.Is(err, sql.ErrNoRows) {
			Problem(w, r, 401, "authentication_required", "Sign in to continue.")
			return
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if r.Header.Get("Origin") != a.origin || !hmac.Equal([]byte(r.Header.Get("X-CSRF-Token")), []byte(csrf(token))) {
				Problem(w, r, 403, "csrf_rejected", "The origin or CSRF token is invalid.")
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actorKey{}, actor)))
	})
}

type actorKey struct{}

func Actor(ctx context.Context) string {
	actor, _ := ctx.Value(actorKey{}).(string)
	return actor
}

func csrf(token string) string {
	mac := hmac.New(sha256.New, []byte(token))
	mac.Write([]byte("infralite session csrf v1"))
	return hex.EncodeToString(mac.Sum(nil))
}

func (a *Auth) requestToken(r *http.Request) string {
	c, err := r.Cookie(a.cookie)
	if err != nil || len(c.Value) != 64 {
		return ""
	}
	return c.Value
}

func (a *Auth) check(ctx context.Context, token string, touch bool) (string, error) {
	if token == "" {
		return "", sql.ErrNoRows
	}
	hash := sha256.Sum256([]byte(token))
	now := a.clock()
	var actor string
	if touch {
		err := a.db.QueryRowContext(ctx, `UPDATE sessions SET idle_until=MIN(expires,MAX(idle_until,?))
   WHERE token_hash=? AND expires>? AND idle_until>? RETURNING user_id`, now.Add(idleTTL).Unix(), hash[:], now.Unix(), now.Unix()).Scan(&actor)
		return actor, err
	}
	err := a.db.QueryRowContext(ctx, "SELECT user_id FROM sessions WHERE token_hash=? AND expires>? AND idle_until>?", hash[:], now.Unix(), now.Unix()).Scan(&actor)
	return actor, err
}

func (a *Auth) StillSignedIn(r *http.Request) bool {
	_, err := a.check(r.Context(), a.requestToken(r), false)
	return err == nil
}

func (a *Auth) setupRequired(ctx context.Context) (bool, error) {
	var count int
	err := a.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users").Scan(&count)
	return count == 0, err
}

type credentials struct {
	Username       string `json:"username"`
	Password       string `json:"password"`
	BootstrapToken string `json:"bootstrapToken,omitempty"`
	Code           string `json:"code,omitempty"`
}

var loginName = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{2,63}$")

func (a *Auth) acquire(w http.ResponseWriter, r *http.Request) bool {
	select {
	case a.hashes <- struct{}{}:
		return true
	default:
		w.Header().Set("Retry-After", "10")
		Problem(w, r, 429, "rate_limited", "Too many authentication requests. Try again shortly.")
		return false
	}
}

func passwordHash(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 2, 64*1024, 1, 32)
}

func (a *Auth) setup(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input credentials
	if !Decode(w, r, &input) {
		return
	}
	required, err := a.setupRequired(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if !required {
		Problem(w, r, 409, "setup_complete", "Administrator setup is already complete.")
		return
	}
	submitted := sha256.Sum256([]byte(input.BootstrapToken))
	if !a.clock().Before(a.bootstrapUntil) || subtle.ConstantTimeCompare(submitted[:], a.bootstrapHash[:]) != 1 {
		Problem(w, r, 403, "invalid_bootstrap", "The bootstrap token is invalid or expired.")
		return
	}
	if !loginName.MatchString(input.Username) || len(input.Password) < 12 || len(input.Password) > 256 {
		Problem(w, r, 422, "invalid_credentials", "Use a 3–64 character username and a password of 12–256 bytes.")
		return
	}
	if !a.acquire(w, r) {
		return
	}
	defer func() { <-a.hashes }()
	var salt [16]byte
	_, _ = rand.Read(salt[:])
	hash := passwordHash(input.Password, salt[:])
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO users(id,username,password_hash,salt)
  SELECT ?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM users)`, Administrator, input.Username, hash, salt[:])
	if err != nil {
		a.fail(w, r, err)
		return
	}
	count, err := result.RowsAffected()
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if count == 0 {
		Problem(w, r, 409, "setup_complete", "Administrator setup is already complete.")
		return
	}
	if err := Audit(ctx, tx, Administrator, "setup", Administrator, "succeeded", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
		a.fail(w, r, err)
		return
	}
	if err := tx.Commit(); err != nil {
		a.fail(w, r, err)
		return
	}
	if err := os.Remove(a.bootstrapFile); err != nil && !errors.Is(err, os.ErrNotExist) {
		a.logger.Warn("could not remove consumed bootstrap token file", "error", err)
	}
	JSON(w, 201, map[string]bool{"setupRequired": false})
}

func (a *Auth) session(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	required, err := a.setupRequired(ctx)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	token := a.requestToken(r)
	actor, err := a.check(ctx, token, true)
	if errors.Is(err, sql.ErrNoRows) {
		JSON(w, 200, map[string]bool{"setupRequired": required, "authenticated": false})
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	JSON(w, 200, map[string]any{"setupRequired": false, "authenticated": true, "actor": actor, "csrfToken": csrf(token)})
}

func (a *Auth) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input credentials
	if !Decode(w, r, &input) {
		return
	}
	if input.BootstrapToken != "" || !loginName.MatchString(input.Username) || len(input.Password) > 256 {
		Problem(w, r, 422, "invalid_credentials", "Check the username and password fields.")
		return
	}
	if !a.attempts.AllowN(a.clock(), 1) {
		w.Header().Set("Retry-After", "10")
		Problem(w, r, 429, "rate_limited", "Too many sign-in attempts. Try again shortly.")
		return
	}
	if !a.acquire(w, r) {
		return
	}
	defer func() { <-a.hashes }()
	ctx := r.Context()
	var saved string
	var salt, want []byte
	err := a.db.QueryRowContext(ctx, "SELECT username,salt,password_hash FROM users WHERE id=?", Administrator).Scan(&saved, &salt, &want)
	if errors.Is(err, sql.ErrNoRows) {
		salt = make([]byte, 16)
		want = make([]byte, 32)
	} else if err != nil {
		a.fail(w, r, err)
		return
	}
	if subtle.ConstantTimeCompare(passwordHash(input.Password, salt), want) != 1 || input.Username != saved {
		if err := Audit(ctx, a.db, "anonymous", "login", Administrator, "denied", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
			a.fail(w, r, err)
			return
		}
		Problem(w, r, 401, "invalid_login", "The username or password is incorrect.")
		return
	}
	proof, err := a.factor(ctx, input.Code)
	if errors.Is(err, errFactor) {
		Problem(w, r, 401, "factor_required", "Enter a valid authenticator or recovery code.")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	now := a.clock()
	token := RandomToken()
	hashed := sha256.Sum256([]byte(token))
	old := sha256.Sum256([]byte(a.requestToken(r)))
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	if err = consumeFactor(ctx, tx, proof); errors.Is(err, errFactor) {
		Problem(w, r, 401, "factor_required", "Enter a valid unused authenticator or recovery code.")
		return
	} else if err != nil {
		a.fail(w, r, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=? OR idle_until<=? OR expires<=?", old[:], now.Unix(), now.Unix()); err != nil {
		a.fail(w, r, err)
		return
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO sessions VALUES (?,?,?,?)", hashed[:], Administrator, now.Add(idleTTL).Unix(), now.Add(absoluteTTL).Unix()); err != nil {
		a.fail(w, r, err)
		return
	}
	if err := Audit(ctx, tx, Administrator, "login", Administrator, "succeeded", w.Header().Get("X-Request-ID"), now); err != nil {
		a.fail(w, r, err)
		return
	}
	if err := tx.Commit(); err != nil {
		a.fail(w, r, err)
		return
	}
	a.setCookie(w, token, int(absoluteTTL.Seconds()))
	JSON(w, 200, map[string]any{"setupRequired": false, "authenticated": true, "actor": Administrator, "csrfToken": csrf(token)})
}

// Reauthenticate checks a fresh password without issuing or replacing a session.
func (a *Auth) Reauthenticate(w http.ResponseWriter, r *http.Request, password string) bool {
	ctx := r.Context()
	actor := Actor(ctx)
	if actor == "" || len(password) == 0 || len(password) > 256 {
		Problem(w, r, 403, "reauthentication_required", "Enter your current administrator password.")
		return false
	}
	if !a.attempts.AllowN(a.clock(), 1) {
		w.Header().Set("Retry-After", "10")
		Problem(w, r, 429, "rate_limited", "Too many password checks. Try again shortly.")
		return false
	}
	if !a.acquire(w, r) {
		return false
	}
	defer func() { <-a.hashes }()
	var salt, want []byte
	if err := a.db.QueryRowContext(ctx, "SELECT salt,password_hash FROM users WHERE id=?", actor).Scan(&salt, &want); err != nil {
		a.fail(w, r, err)
		return false
	}
	if subtle.ConstantTimeCompare(passwordHash(password, salt), want) != 1 {
		if err := Audit(ctx, a.db, actor, "reauthenticate", actor, "denied", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
			a.fail(w, r, err)
			return false
		}
		Problem(w, r, 403, "reauthentication_failed", "The administrator password is incorrect.")
		return false
	}
	return true
}

func (a *Auth) logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	token := sha256.Sum256([]byte(a.requestToken(r)))
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM sessions WHERE token_hash=?", token[:]); err != nil {
		a.fail(w, r, err)
		return
	}
	if err := Audit(ctx, tx, Administrator, "logout", Administrator, "succeeded", w.Header().Get("X-Request-ID"), a.clock()); err != nil {
		a.fail(w, r, err)
		return
	}
	if err := tx.Commit(); err != nil {
		a.fail(w, r, err)
		return
	}
	a.setCookie(w, "", -1)
	w.WriteHeader(http.StatusNoContent)
}

func (a *Auth) setCookie(w http.ResponseWriter, token string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: a.cookie, Value: token, Path: "/", HttpOnly: true, Secure: a.secure, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (a *Auth) fail(w http.ResponseWriter, r *http.Request, err error) {
	a.logger.Error("authentication state unavailable", "requestId", w.Header().Get("X-Request-ID"), "error", err)
	Problem(w, r, 503, "state_unavailable", "Authentication state is unavailable.")
}
