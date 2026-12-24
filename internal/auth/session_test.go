package auth

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestSessionLifecycle(t *testing.T) {
	store := NewSessionStore()
	token, err := store.Start(Identity{Username: "alice", Role: RoleUser, Via: "password"})
	if err != nil || token == "" {
		t.Fatalf("start: %v %q", err, token)
	}
	if identity, ok := store.Lookup(token); !ok || identity.Username != "alice" || !identity.Role.AtLeast(RoleUser) {
		t.Fatalf("lookup: %v %v", identity, ok)
	}
	if _, ok := store.Lookup(token + "x"); ok {
		t.Fatal("unknown token accepted")
	}
	if _, ok := store.Lookup(""); ok {
		t.Fatal("empty token accepted")
	}
	store.End(token)
	if _, ok := store.Lookup(token); ok {
		t.Fatal("revoked token accepted")
	}
	// Distinct tokens per session.
	second, _ := store.Start(Identity{Username: "alice", Role: RoleUser})
	if second == token {
		t.Fatal("token reuse")
	}
}

func TestSessionExpiry(t *testing.T) {
	store := NewSessionStore()
	token, err := store.Start(Identity{Username: "bob", Role: RoleViewer})
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	key := tokenHash(token)
	session := store.sessions[key]
	session.expires = time.Now().Add(-time.Second)
	store.sessions[key] = session
	store.mu.Unlock()
	if _, ok := store.Lookup(token); ok {
		t.Fatal("expired token accepted")
	}
}

// tryLogin makes one attempt and reports whether it was evaluated.
func tryLogin(t *testing.T, limiter *LoginLimiter, name string, succeed bool) bool {
	t.Helper()
	evaluated := false
	admitted, err := limiter.Attempt(t.Context(), name, func() bool { evaluated = true; return succeed })
	if err != nil || admitted != evaluated {
		t.Fatalf("%s: admitted=%t evaluated=%t %v", name, admitted, evaluated, err)
	}
	return admitted
}

func newTestLimiter() (*LoginLimiter, *time.Time) {
	limiter, clock := NewLoginLimiter(), time.Now()
	limiter.now = func() time.Time { return clock }
	return limiter, &clock
}

func TestLoginLimiterBlocksAfterFailures(t *testing.T) {
	limiter, _ := newTestLimiter()
	for i := range 5 {
		if !tryLogin(t, limiter, "carol", false) {
			t.Fatalf("blocked after %d failures", i)
		}
	}
	if tryLogin(t, limiter, "carol", true) {
		t.Fatal("sixth attempt allowed during lockout")
	}
	if !tryLogin(t, limiter, "dave", true) {
		t.Fatal("lockout leaked to another account")
	}
	// A success clears the failures before it, so five more fit again.
	for _, succeed := range []bool{false, false, false, false, true, false, false, false, false, false} {
		if !tryLogin(t, limiter, "erin", succeed) {
			t.Fatal("failures before a success still count")
		}
	}
}

func TestLoginLimiterLocksForEveryFailureCount(t *testing.T) {
	limiter, clock := newTestLimiter()
	for failures := 1; failures <= 200; failures++ {
		if !tryLogin(t, limiter, "carol", false) {
			t.Fatalf("still locked 15 minutes after failure %d", failures-1)
		}
		if failures < 5 {
			continue
		}
		*clock = clock.Add(29 * time.Second)
		if tryLogin(t, limiter, "carol", false) {
			t.Fatalf("no 30-second lockout after %d consecutive failures", failures)
		}
		*clock = clock.Add(15*time.Minute - 29*time.Second)
	}
}

func TestLoginLimiterCountsAttemptsStillBeingEvaluated(t *testing.T) {
	limiter, clock := newTestLimiter()
	for range 4 {
		tryLogin(t, limiter, "carol", false)
	}
	// One attempt remains, and after a lockout there is again only one.
	for _, state := range []string{"fifth attempt", "expired lockout"} {
		if _, err := limiter.Attempt(t.Context(), "carol", func() bool {
			if tryLogin(t, limiter, "carol", false) {
				t.Errorf("%s: a second guess was evaluated at the same time", state)
			}
			return false
		}); err != nil {
			t.Fatal(err)
		}
		*clock = clock.Add(30 * time.Second)
	}
}

func TestLoginLimiterCancelledAttemptLeavesNothingBehind(t *testing.T) {
	limiter, _ := newTestLimiter()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for range concurrentLogins {
		limiter.slots <- struct{}{}
	}
	for range 10 {
		if admitted, err := limiter.Attempt(ctx, "carol", func() bool {
			t.Error("evaluated without a free slot")
			return true
		}); admitted || err == nil {
			t.Fatalf("admitted=%t %v", admitted, err)
		}
	}
	for range concurrentLogins {
		<-limiter.slots
	}
	if len(limiter.attempts) != 0 || !tryLogin(t, limiter, "carol", true) {
		t.Fatal("a cancelled attempt counted against the account")
	}
	if len(limiter.attempts) != 0 || len(limiter.slots) != 0 {
		t.Fatal("a finished attempt kept its entry or slot")
	}
}

func TestLoginLimiterFloodIsBoundedAndKeepsLockouts(t *testing.T) {
	limiter, clock := newTestLimiter()
	for range 5 {
		tryLogin(t, limiter, "admin", false)
	}
	for i := range maxLoginNames + 100 {
		*clock = clock.Add(time.Microsecond)
		if !tryLogin(t, limiter, fmt.Sprintf("ghost%d", i), false) {
			t.Fatalf("new name refused after %d others", i)
		}
	}
	if len(limiter.attempts) != maxLoginNames {
		t.Fatalf("limiter holds %d names, want %d", len(limiter.attempts), maxLoginNames)
	}
	if tryLogin(t, limiter, "admin", true) {
		t.Fatal("failures for other names cleared a lockout")
	}
}

func TestRoles(t *testing.T) {
	if !RoleAdmin.AtLeast(RoleUser) || !RoleAdmin.AtLeast(RoleViewer) || !RoleUser.AtLeast(RoleViewer) {
		t.Fatal("rank ordering broken")
	}
	if RoleViewer.AtLeast(RoleUser) || RoleUser.AtLeast(RoleAdmin) {
		t.Fatal("rank escalation broken")
	}
	if Role("root").Valid() || Role("").Valid() {
		t.Fatal("unknown roles valid")
	}
	if _, err := ParseRole("auditor"); err == nil {
		t.Fatal("parsed unknown role")
	}
	if role, err := ParseRole("admin"); err != nil || role != RoleAdmin {
		t.Fatalf("parse admin: %v %v", role, err)
	}
	if Highest([]Role{RoleViewer, RoleUser}) != RoleUser || Highest(nil) != RoleViewer {
		t.Fatal("highest misbehaves")
	}
}
