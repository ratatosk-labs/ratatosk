package auth

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The local admin (SPEC §10): one account, created with a setup code from
// the log, its password kept as a PBKDF2 hash.
const (
	AdminSecret    = "admin_password" // store name of the password hash
	pbkdf2Rounds   = 600_000
	minPasswordLen = 12
)

var (
	localAdmin = User{Sub: "local:admin", Name: "admin", Role: Admin}
	anonymous  = User{Sub: "anonymous", Name: "anonymous", Role: Admin}
)

func hashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, password, salt, pbkdf2Rounds, 32)
	if err != nil {
		return "", err
	}
	enc := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Rounds, enc(salt), enc(key)), nil
}

func checkPassword(hash, password string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	rounds, err := strconv.Atoi(parts[1])
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || err1 != nil || err2 != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, password, salt, rounds, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// passwordTag names a password hash in sessions, so a reset ends them.
func passwordTag(hash string) string {
	if hash == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(hash))
	return hex.EncodeToString(sum[:8])
}

// localLogin signs the admin in with the password, or creates the account
// when the setup code is given. Attempts run one at a time and a failed one
// holds the next for failDelay.
func (a *Auth) localLogin(w http.ResponseWriter, r *http.Request) {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		localError(w, http.StatusUnsupportedMediaType, "send application/json")
		return
	}
	var req struct{ Password, Code string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		localError(w, http.StatusBadRequest, "invalid request")
		return
	}
	a.loginMu.Lock()
	defer a.loginMu.Unlock()
	fail := func(status int, msg string) {
		slog.Warn("local login failed", "addr", r.RemoteAddr, "reason", msg)
		time.Sleep(a.failDelay)
		localError(w, status, msg)
	}
	a.mu.Lock()
	hash, code := a.hash, a.setupCode
	a.mu.Unlock()
	if hash == "" {
		given := strings.ToUpper(strings.TrimSpace(req.Code))
		switch {
		case subtle.ConstantTimeCompare([]byte(given), []byte(code)) != 1:
			fail(http.StatusUnauthorized, "wrong setup code")
			return
		case len([]rune(req.Password)) < minPasswordLen:
			localError(w, http.StatusBadRequest, fmt.Sprintf("the password needs at least %d characters", minPasswordLen))
			return
		}
		h, err := hashPassword(req.Password)
		if err == nil {
			err = a.store.SetSecret(r.Context(), AdminSecret, h)
		}
		if err != nil {
			slog.Error("local admin setup", "err", err)
			localError(w, http.StatusInternalServerError, "the account could not be saved")
			return
		}
		a.mu.Lock()
		a.hash, a.setupCode = h, ""
		a.mu.Unlock()
		hash = h
		slog.Info("local admin created", "addr", r.RemoteAddr)
	} else if !checkPassword(hash, req.Password) {
		fail(http.StatusUnauthorized, "wrong password")
		return
	}
	slog.Info("login", "sub", localAdmin.Sub, "role", localAdmin.Role)
	a.startSession(w, localAdmin, passwordTag(hash))
	w.WriteHeader(http.StatusNoContent)
}

func localError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// mode tells the login page what to show: the SSO button, the password
// form (setup: with the setup code), or nothing.
func (a *Auth) mode(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	setup := a.cfg.Mode == "local" && a.hash == ""
	a.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"mode": a.cfg.Mode, "setup": setup})
}
