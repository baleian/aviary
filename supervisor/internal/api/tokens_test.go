package api

import (
	"testing"
	"testing/synctest"
	"time"

	"aviary/supervisor/internal/auth"
)

// A token is kept once, however many requests bring it or an older one. It is
// kept again after a while, since the event log can lose it.
func TestKeptTokens(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var kept keptTokens
		began := time.Now()
		// The minutes count from the beginning.
		token := func(who string, issued, expires int) auth.Caller {
			at := func(minutes int) time.Time { return began.Add(time.Duration(minutes) * time.Minute) }
			return auth.Caller{Issuer: "test", Subject: who, Issued: at(issued), Expiry: at(expires)}
		}
		check := func(when string, want bool, token auth.Caller) {
			t.Helper()
			if got := kept.replaces(token); got != want {
				t.Errorf("%s: keeps it = %t, want %t", when, got, want)
			}
		}
		check("the first token", true, token("alice", -5, 60))
		check("the same token", false, token("alice", -5, 60))
		check("a newer one that ends sooner", true, token("alice", -3, 5))
		check("the one before, which lasts longer", false, token("alice", -5, 60))
		check("a token of another person", true, token("bob", -9, 5))
		namesake := token("alice", -9, 5)
		namesake.Issuer = "another"
		check("a token of a namesake at another issuer", true, namesake)
		time.Sleep(keptFor - time.Second)
		check("the same token", false, token("alice", -3, 5))
		time.Sleep(time.Second)
		check("the same token after a while", true, token("alice", -3, 5))
		check("and once more", false, token("alice", -3, 5))

		brief := token("alice", 0, 5)
		brief.Expiry = time.Now().Add(time.Second)
		check("one that ends at once", true, brief)
		check("an older one before that", false, token("alice", -3, 5))
		time.Sleep(time.Second)
		check("an older one after that", true, token("alice", -3, 5))
	})
}

// Of tokens that do not tell when they were issued, the last one counts.
func TestKeptTokensWithoutTheirTimes(t *testing.T) {
	var kept keptTokens
	first := auth.Caller{Issuer: "test", Subject: "alice", Expiry: time.Now().Add(time.Hour)}
	second, telling := first, first
	second.Expiry, telling.Issued = second.Expiry.Add(-time.Minute), time.Now()
	for n, step := range []struct {
		token auth.Caller
		want  bool
	}{{first, true}, {first, false}, {second, true}, {second, false}, {first, true}, {telling, true}, {first, true}} {
		if got := kept.replaces(step.token); got != step.want {
			t.Errorf("request %d: keeps its token = %t, want %t", n+1, got, step.want)
		}
	}
}
