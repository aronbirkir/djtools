package main

/*
#cgo LDFLAGS: -framework AVFoundation -framework Foundation
#include <stdlib.h>
#import <Foundation/Foundation.h>
#import <AVFoundation/AVFoundation.h>

// The one player. This file is compiled without ARC, so it is retained by
// alloc and released by hand.
static AVAudioPlayer *djPlayer = nil;

static void playerStop(void) {
	if (djPlayer != nil) {
		[djPlayer stop];
		[djPlayer release];
		djPlayer = nil;
	}
}

static int playerStart(const char *path) {
	@autoreleasepool {
		NSString *p = [NSString stringWithUTF8String:path];
		if (p == nil) {
			return 0;
		}
		NSError *err = nil;
		AVAudioPlayer *next = [[AVAudioPlayer alloc] initWithContentsOfURL:[NSURL fileURLWithPath:p] error:&err];
		if (next == nil) {
			return 0;
		}
		playerStop();
		djPlayer = next;
		if (![djPlayer play]) {
			playerStop();
			return 0;
		}
		return 1;
	}
}

static int playerPlaying(void) {
	return djPlayer != nil && [djPlayer isPlaying] ? 1 : 0;
}

static void playerSkip(double seconds) {
	if (djPlayer == nil) {
		return;
	}
	NSTimeInterval t = djPlayer.currentTime + seconds;
	if (t < djPlayer.duration) {
		djPlayer.currentTime = t;
	}
}
*/
import "C"

import (
	"errors"
	"sync"
	"unsafe"
)

// newPlayer is the system's player: AVAudioPlayer.
func newPlayer() player { return &avPlayer{} }

// avPlayer guards the one AVAudioPlayer: its calls come one at a time.
type avPlayer struct{ mu sync.Mutex }

func (p *avPlayer) Available() bool { return true }

func (p *avPlayer) Play(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	cpath := C.CString(path)
	defer C.free(unsafe.Pointer(cpath))
	if C.playerStart(cpath) == 0 {
		return errors.New("the file could not be played")
	}
	return nil
}

func (p *avPlayer) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	C.playerStop()
}

func (p *avPlayer) Skip(seconds float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	C.playerSkip(C.double(seconds))
}

func (p *avPlayer) Playing() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return C.playerPlaying() != 0
}
