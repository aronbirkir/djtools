//go:build !darwin

package main

// newTokenStore is the system's place for the token: none here.
func newTokenStore() tokenStore { return noStore{} }

type noStore struct{}

func (noStore) Get() (string, error) { return "", nil }
func (noStore) Set(string) error     { return errNoTokenStore }
func (noStore) Delete() error        { return errNoTokenStore }
