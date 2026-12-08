package main

import (
	"errors"
	"strings"
	"unicode"

	"github.com/aronbirkir/djtools/internal/enrich"
)

// tokenStore keeps the Discogs token between runs, outside the config file.
// Get gives "" and no error when nothing is stored.
type tokenStore interface {
	Get() (string, error)
	Set(token string) error
	Delete() error
}

// errNoTokenStore is what the store of a system without one answers.
var errNoTokenStore = errors.New("this system has no place to keep the token; set " + enrich.TokenEnv + " and start the app again")

// discogsToken is the token to use: the environment's when it has one, then
// the store's. fromEnv says which. The store is not asked when the
// environment answers. An error is the store's, and comes with no token.
func discogsToken(getenv func(string) string, store tokenStore) (token string, fromEnv bool, err error) {
	if t := strings.TrimSpace(getenv(enrich.TokenEnv)); t != "" {
		return t, true, nil
	}
	t, err := store.Get()
	if err != nil {
		return "", false, err
	}
	return strings.TrimSpace(t), false, nil
}

// cleanToken is a pasted token without the white space around it. A token
// has no white space or control character inside. The error never repeats
// what was pasted.
func cleanToken(pasted string) (string, error) {
	t := strings.TrimSpace(pasted)
	if t == "" {
		return "", errors.New("paste the token first")
	}
	for _, r := range t {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return "", errors.New("that does not look like a token: it has a space or a line break in it")
		}
	}
	return t, nil
}
