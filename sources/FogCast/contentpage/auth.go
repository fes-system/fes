// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"sync"
	"time"
)

// AuthConfig configures PIN/session authentication for the LAN content page.
type AuthConfig struct {
	Now          func() time.Time
	FailureDelay func() time.Duration
	PINOff       bool
}

// Auth manages the 6-digit TV PIN, failure rotation, CSRF header check, and
// session cookies shared across DE25 Linux and DE25 FesOS.
type Auth struct {
	nowFn   func() time.Time
	delayFn func() time.Duration

	mu       sync.Mutex
	pin      string
	pinOff   bool
	failures int
	sessions map[string]time.Time

	tries sync.Mutex
}

// GeneratePIN returns a cryptographically random 6-digit numeric PIN.
func GeneratePIN() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("contentpage PIN: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// NewAuth constructs an Auth state with a fresh 6-digit PIN.
func NewAuth(cfg AuthConfig) (*Auth, error) {
	pin, err := GeneratePIN()
	if err != nil {
		return nil, err
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	delayFn := cfg.FailureDelay
	if delayFn == nil {
		delayFn = func() time.Duration { return DefaultFailureDelay }
	}
	return &Auth{
		nowFn:    nowFn,
		delayFn:  delayFn,
		pin:      pin,
		pinOff:   cfg.PINOff,
		sessions: make(map[string]time.Time),
	}, nil
}

// PIN returns the current 6-digit PIN shown on the TV.
func (a *Auth) PIN() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pin
}

// PINRequired reports whether API requests require a logged-in session cookie.
func (a *Auth) PINRequired() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.pinOff
}

// SetPINRequired enables or disables the PIN requirement. Re-enabling clears
// existing sessions so every browser must enter the PIN again.
func (a *Auth) SetPINRequired(required bool) {
	a.mu.Lock()
	if required && a.pinOff {
		a.sessions = make(map[string]time.Time)
	}
	a.pinOff = !required
	a.mu.Unlock()
}

// ValidSession reports whether token corresponds to an unexpired session.
func (a *Auth) ValidSession(token string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	expires, ok := a.sessions[token]
	if !ok {
		return false
	}
	if a.nowFn().After(expires) {
		delete(a.sessions, token)
		return false
	}
	return true
}

// Authorized wraps next to require Header == "1" and, when PIN is required, a
// valid SessionCookie.
func (a *Auth) Authorized(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(Header) != "1" {
			WriteError(w, http.StatusForbidden, "FORBIDDEN", "request is missing the content page header")
			return
		}
		if a.PINRequired() {
			cookie, err := r.Cookie(SessionCookie)
			if err != nil || !a.ValidSession(cookie.Value) {
				WriteError(w, http.StatusUnauthorized, "UNAUTHORIZED", "enter the PIN shown on the TV")
				return
			}
		}
		next(w, r)
	}
}

// HandleLogin validates POST /api/login {"pin": "......"} and sets the session cookie.
func (a *Auth) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(Header) != "1" {
		WriteError(w, http.StatusForbidden, "FORBIDDEN", "request is missing the content page header")
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	var body struct {
		PIN string `json:"pin"`
	}
	if err := dec.Decode(&body); err != nil {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid JSON request body")
		return
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		WriteError(w, http.StatusBadRequest, "BAD_REQUEST", "trailing data in JSON body")
		return
	}

	a.tries.Lock()
	defer a.tries.Unlock()
	a.mu.Lock()
	ok := len(body.PIN) == len(a.pin) && subtle.ConstantTimeCompare([]byte(body.PIN), []byte(a.pin)) == 1
	if !ok {
		a.failures++
		if a.failures >= PINTries {
			if pin, err := GeneratePIN(); err == nil {
				a.pin = pin
				a.failures = 0
			}
		}
		delay := a.delayFn()
		a.mu.Unlock()
		if delay > 0 {
			time.Sleep(delay)
		}
		WriteError(w, http.StatusUnauthorized, "WRONG_PIN", "that PIN is not the one on the TV")
		return
	}
	a.failures = 0
	now := a.nowFn()
	for token, expires := range a.sessions {
		if now.After(expires) {
			delete(a.sessions, token)
		}
	}
	if len(a.sessions) >= MaxSessions {
		var oldest string
		for token, expires := range a.sessions {
			if oldest == "" || expires.Before(a.sessions[oldest]) {
				oldest = token
			}
		}
		delete(a.sessions, oldest)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		a.mu.Unlock()
		WriteError(w, http.StatusInternalServerError, "INTERNAL", "could not start a session")
		return
	}
	token := hex.EncodeToString(raw)
	a.sessions[token] = now.Add(SessionTTL)
	a.mu.Unlock()
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(SessionTTL / time.Second),
	})
	WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// HandleLogout clears the current session cookie.
func (a *Auth) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(SessionCookie); err == nil {
		a.mu.Lock()
		delete(a.sessions, cookie.Value)
		a.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
	WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// NoStore attaches Cache-Control: no-store to every response.
func NoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// WriteJSON encodes value as JSON with the given HTTP status.
func WriteJSON(w http.ResponseWriter, status int, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		http.Error(w, "internal encoding error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

// WriteError encodes a standard contentpage JSON error envelope.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	WriteJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}
