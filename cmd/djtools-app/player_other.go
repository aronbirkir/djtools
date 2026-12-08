//go:build !darwin

package main

import "errors"

// newPlayer is the system's player: none here.
func newPlayer() player { return noPlayer{} }

type noPlayer struct{}

func (noPlayer) Available() bool   { return false }
func (noPlayer) Play(string) error { return errors.New("playing is not supported on this system") }
func (noPlayer) Stop()             {}
func (noPlayer) Skip(float64)      {}
func (noPlayer) Playing() bool     { return false }
