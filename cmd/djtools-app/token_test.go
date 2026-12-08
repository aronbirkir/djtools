package main

import (
	"errors"
	"testing"

	"github.com/aronbirkir/djtools/internal/enrich"
)

// memoryStore is a tokenStore that keeps the token in memory.
type memoryStore struct {
	token string
	err   error
}

func (m *memoryStore) Get() (string, error) { return m.token, m.err }

func (m *memoryStore) Set(t string) error {
	if m.err != nil {
		return m.err
	}
	m.token = t
	return nil
}

func (m *memoryStore) Delete() error {
	if m.err != nil {
		return m.err
	}
	m.token = ""
	return nil
}

func env(value string) func(string) string {
	return func(name string) string {
		if name == enrich.TokenEnv {
			return value
		}
		return ""
	}
}

func TestTheEnvironmentTokenGoesBeforeTheStoredOne(t *testing.T) {
	const fromEnv, stored = "env-token", "stored-token"
	got, isEnv, err := discogsToken(env("  "+fromEnv+"\n"), &memoryStore{token: stored})
	if got != fromEnv || !isEnv || err != nil {
		t.Errorf("with both: %q, from env %v, %v", got, isEnv, err)
	}
	got, isEnv, err = discogsToken(env(""), &memoryStore{token: stored})
	if got != stored || isEnv || err != nil {
		t.Errorf("stored only: %q, from env %v, %v", got, isEnv, err)
	}
	got, _, err = discogsToken(env(""), &memoryStore{})
	if got != "" || err != nil {
		t.Errorf("none: %q, %v", got, err)
	}
}

func TestAStoreThatFailsGivesNoTokenAndTheError(t *testing.T) {
	boom := errors.New("locked")
	got, _, err := discogsToken(env(""), &memoryStore{token: "x", err: boom})
	if got != "" || !errors.Is(err, boom) {
		t.Errorf("a failing store gave %q, %v", got, err)
	}
	// With a token in the environment the store is not asked at all.
	if got, _, err := discogsToken(env("e"), &memoryStore{err: boom}); got != "e" || err != nil {
		t.Errorf("env token with a failing store: %q, %v", got, err)
	}
}

func TestCleanTokenTrimsAndRefusesWhatIsNotAToken(t *testing.T) {
	if got, err := cleanToken("  abc123\n"); got != "abc123" || err != nil {
		t.Errorf("cleanToken = %q, %v", got, err)
	}
	for _, bad := range []string{"", "   ", "two words", "line\nbreak"} {
		if _, err := cleanToken(bad); err == nil {
			t.Errorf("cleanToken(%q) gave no error", bad)
		}
	}
}
