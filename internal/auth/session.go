package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"net/http"
	"sync"
	"time"
)

// Session lifetime is absolute: a session ends 12 hours after sign-in and all
// sessions end when the process exits, because the store is memory-only.
const (
	SessionLifetime = 12 * time.Hour
	sessionTokenBit = 256
)

// SessionCookie is the browser cookie name for workspace sessions.
const SessionCookie = "triagelab_session"

// Identity is the authenticated actor attached to a session or, for an API
// client, to one request. A client's Username is its ClientActor name and its
// Role is empty, so it passes no role check.
type Identity struct {
	Username string
	Role     Role
	// Via records how the actor authenticated: "password", "oidc", or
	// "oauth" for an API client.
	Via string
	// CredentialDigest binds a password session to the encoded password hash
	// that authenticated it so password resets end existing sessions.
	CredentialDigest [sha256.Size]byte
}

// PasswordDigest returns a fixed-size digest of an encoded password hash for
// binding password sessions without keeping hash material in session state.
func PasswordDigest(encodedHash string) [sha256.Size]byte {
	return sha256.Sum256([]byte(encodedHash))
}

// SessionStore authenticates browser sessions with random tokens. Only the
// SHA-256 of each token is retained, so process memory does not hold usable
// credentials.
type SessionStore struct {
	mu       sync.Mutex
	sessions map[[sha256.Size]byte]storedSession
}

type storedSession struct {
	identity Identity
	expires  time.Time
}

// NewSessionStore creates an empty store.
func NewSessionStore() *SessionStore {
	return &SessionStore{sessions: map[[sha256.Size]byte]storedSession{}}
}

// Start creates a session and returns the cookie value to send to the browser.
func (s *SessionStore) Start(identity Identity) (string, error) {
	raw := make([]byte, sessionTokenBit/8)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := encodeToken(raw)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions == nil {
		s.sessions = map[[sha256.Size]byte]storedSession{}
	}
	now := time.Now()
	s.sessions[tokenHash(token)] = storedSession{identity: identity, expires: now.Add(SessionLifetime)}
	// Sweep expired sessions opportunistically; the map stays small because
	// this workspace has a handful of accounts.
	for key, session := range s.sessions {
		if session.expires.Before(now) {
			delete(s.sessions, key)
		}
	}
	return token, nil
}

// Lookup resolves a cookie value to its identity. Expired or unknown tokens
// fail with ok=false.
func (s *SessionStore) Lookup(token string) (Identity, bool) {
	if token == "" {
		return Identity{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	session, ok := s.sessions[tokenHash(token)]
	if !ok || time.Now().After(session.expires) {
		return Identity{}, false
	}
	return session.identity, true
}

// End revokes a session token.
func (s *SessionStore) End(token string) {
	if token == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, tokenHash(token))
}

// SessionCookieFor builds the session cookie for a response. The cookie is
// Host-only and SameSite=Strict. Secure follows the transport: it is set only
// when secure reports that the request arrived over TLS. The UI is reached
// over plain HTTP through a loopback port forward, and browsers that do not
// treat http://localhost as trustworthy silently drop Secure cookies there.
func SessionCookieFor(token string, maxAge int, secure bool) *http.Cookie {
	return &http.Cookie{Name: SessionCookie, Value: token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteStrictMode, MaxAge: maxAge, Secure: secure}
}

func encodeToken(raw []byte) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	out := make([]byte, 0, len(raw)*8/6+1)
	buffer, bits := 0, 0
	for _, b := range raw {
		buffer = buffer<<8 | int(b)
		bits += 8
		for bits >= 6 {
			bits -= 6
			out = append(out, alphabet[(buffer>>bits)&0x3f])
		}
	}
	if bits > 0 {
		out = append(out, alphabet[(buffer<<(6-bits))&0x3f])
	}
	return string(out)
}

func tokenHash(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

const (
	// freeLoginAttempts may fail in a row before an account is held.
	freeLoginAttempts = 5
	loginHoldBase     = 30 * time.Second
	loginHoldMax      = 15 * time.Minute
	// concurrentLogins bounds the password hashes computed at once for
	// callers that have not signed in yet.
	concurrentLogins = 2
	// maxLoginNames bounds memory. Replacing every entry takes this many
	// password hashes, which outlasts the longest hold.
	maxLoginNames = 1 << 15
)

// LoginLimiter slows password guessing: after five consecutive failures an
// account is held for a growing delay. It is memory-only and per-process.
// Names that have no account are tracked in the same way, so a refusal does
// not reveal which names exist.
type LoginLimiter struct {
	slots    chan struct{}
	mu       sync.Mutex
	attempts map[string]*loginAttempt
	now      func() time.Time
}

type loginAttempt struct {
	failures int
	// evaluating counts admitted attempts whose result is not known yet.
	evaluating int
	// heldUntil is the time of the last failure plus any hold it caused.
	heldUntil time.Time
}

// NewLoginLimiter creates an empty limiter.
func NewLoginLimiter() *LoginLimiter {
	return &LoginLimiter{slots: make(chan struct{}, concurrentLogins),
		attempts: map[string]*loginAttempt{}, now: time.Now}
}

// Attempt runs verify, which reports whether the sign-in succeeded, and
// records its result. It returns false without running verify while the
// account is held or its remaining attempts are already being evaluated. A
// context that ends before verify can start returns an error and counts
// nothing.
func (l *LoginLimiter) Attempt(ctx context.Context, username string, verify func() bool) (bool, error) {
	select {
	case l.slots <- struct{}{}:
		defer func() { <-l.slots }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if !l.admit(username) {
		return false, nil
	}
	succeeded := false
	defer func() { l.record(username, succeeded) }()
	succeeded = verify()
	return true, nil
}

func (l *LoginLimiter) admit(username string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	attempt, ok := l.attempts[username]
	if !ok {
		if len(l.attempts) >= maxLoginNames {
			l.forgetOldestLocked()
		}
		attempt = &loginAttempt{}
		l.attempts[username] = attempt
	}
	// After a hold ends, one attempt at a time decides whether it returns.
	if l.now().Before(attempt.heldUntil) || attempt.evaluating >= max(1, freeLoginAttempts-attempt.failures) {
		return false
	}
	attempt.evaluating++
	return true
}

func (l *LoginLimiter) record(username string, succeeded bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	attempt := l.attempts[username]
	attempt.evaluating--
	if succeeded {
		attempt.failures, attempt.heldUntil = 0, time.Time{}
		if attempt.evaluating == 0 {
			delete(l.attempts, username)
		}
		return
	}
	attempt.failures++
	attempt.heldUntil = l.now()
	if extra := attempt.failures - freeLoginAttempts; extra >= 0 {
		// Five doublings already exceed the maximum; more would overflow.
		attempt.heldUntil = attempt.heldUntil.Add(min(loginHoldBase<<min(extra, 5), loginHoldMax))
	}
}

// forgetOldestLocked drops the entry whose hold or last failure is furthest
// in the past, so a flood of other names cannot end a hold early.
func (l *LoginLimiter) forgetOldestLocked() {
	oldest := ""
	var heldUntil time.Time
	for name, attempt := range l.attempts {
		if attempt.evaluating == 0 && (oldest == "" || attempt.heldUntil.Before(heldUntil)) {
			oldest, heldUntil = name, attempt.heldUntil
		}
	}
	delete(l.attempts, oldest)
}
