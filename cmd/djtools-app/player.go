package main

// player plays one audio file at a time, so a track can be heard before its
// genre is chosen. It only reads the file.
type player interface {
	// Available says whether this system can play at all; when it cannot,
	// the screen shows no Play button.
	Available() bool
	// Play stops what is playing and starts the file at path.
	Play(path string) error
	Stop()
	// Skip moves on by seconds in what is playing, when that much is left.
	Skip(seconds float64)
	// Playing says whether a file is playing now: false once it has ended.
	Playing() bool
}

// skipSeconds is how far the skip button moves on: past an intro in a few
// presses.
const skipSeconds = 30
