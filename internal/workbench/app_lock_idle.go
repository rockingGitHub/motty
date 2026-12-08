package workbench

import (
	"fmt"
	"time"
)

// defaultAppLockIdleMinutes is what a state file that says nothing gets: five
// minutes without input locks the profile, the same default a fresh install
// starts from.
const defaultAppLockIdleMinutes = 5

// idleCheckInterval is how often the watcher wakes to compare the last input
// against the threshold. A few seconds of granularity is invisible next to a
// threshold measured in minutes, and keeps a background ticker cheap.
const idleCheckInterval = 5 * time.Second

// settingsAppLockIdleChoices are the inactivity thresholds the settings page
// offers. Zero means "never": the watcher stays off. The count fits
// settingsChoiceMax, the widest a choice row may be.
var settingsAppLockIdleChoices = [...]time.Duration{
	0,
	time.Minute,
	5 * time.Minute,
	10 * time.Minute,
	30 * time.Minute,
}

// normalizeAppLockIdleMinutes makes a saved threshold a usable one. An allowed
// value is kept; anything else (a missing key, zero, or a damaged file) falls
// back to the default. Zero is never returned here: "never" is recorded with a
// separate flag, so an absent key cannot be mistaken for a deliberate off.
func normalizeAppLockIdleMinutes(minutes int) int {
	switch minutes {
	case 1, 5, 10, 30:
		return minutes
	default:
		return defaultAppLockIdleMinutes
	}
}

// appLockIdleDuration is the threshold a saved state describes, or the default
// when the file says nothing and "never" was not chosen.
func appLockIdleDuration(saved savedState) time.Duration {
	if saved.AppLockIdleOff {
		return 0
	}
	return time.Duration(normalizeAppLockIdleMinutes(saved.AppLockIdleMinutes)) * time.Minute
}

// noteActivity records that the user interacted with this profile now. It is
// shared across the windows of one profile through their common protection, so
// input in any window resets every window's idle clock.
func (state *State) noteActivity() {
	if p := state.appProtection; p != nil {
		p.lastActivity.Store(time.Now().UnixNano())
	}
}

// idleExpired reports whether the threshold has passed since the last recorded
// activity. Read on the window thread, where state.appLockIdle is written, and
// only the shared timestamp crosses goroutines (atomic).
func (state *State) idleExpired() bool {
	p := state.appProtection
	if p == nil || state.appLockIdle <= 0 {
		return false
	}
	last := p.lastActivity.Load()
	if last == 0 {
		return false
	}
	return time.Since(time.Unix(0, last)) >= state.appLockIdle
}

// shouldIdleLock reports whether the watcher should be running for this window.
func (state *State) shouldIdleLock() bool {
	return !state.elevated &&
		state.appLockIdle > 0 &&
		state.appLockEnabled() &&
		!state.appLocked() &&
		!state.appLockBusy()
}

// syncIdleLock starts the watcher when it should run and stops it otherwise. It
// is safe to call repeatedly: a running watcher reads the threshold live each
// tick, so changing the value does not require a restart, only crossing the
// on/off boundary does.
func (state *State) syncIdleLock() {
	if state.shouldIdleLock() {
		state.startIdleLock()
	} else {
		state.stopIdleLock()
	}
}

// startIdleLock begins the background watcher if it is not already running. It
// stamps activity first, so the clock starts from "now" rather than from
// whenever the profile was last touched before the watcher existed.
func (state *State) startIdleLock() {
	if state.idleStop != nil {
		return
	}
	state.noteActivity()
	stop := make(chan struct{})
	state.idleStop = stop
	go state.idleLoop(stop)
}

// stopIdleLock ends the watcher goroutine. Idempotent; called from the window
// thread only.
func (state *State) stopIdleLock() {
	if state.idleStop != nil {
		close(state.idleStop)
		state.idleStop = nil
	}
}

// idleLoop ticks until stopped, asking the window thread to lock the profile
// once inactivity reaches the threshold. The decision itself is made on the
// window thread (tryIdleLock), so no State field is read from this goroutine.
func (state *State) idleLoop(stop chan struct{}) {
	// One ticker per window while unlocked, stopped when the profile locks or
	// the window closes; it starts no frames and reads no files.
	ticker := time.NewTicker(idleCheckInterval) //appaudit:allow idle watcher lives until lock or close
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if state.post == nil {
				continue
			}
			state.post(state.tryIdleLock)
		}
	}
}

// tryIdleLock locks the profile if the threshold has genuinely passed and the
// profile is still lockable. It runs on the window thread, posted by the
// watcher, so a user who became active between the tick and the dispatch is not
// locked. lockApplication is idempotent and seals every window of the profile.
func (state *State) tryIdleLock() {
	if !state.shouldIdleLock() || !state.idleExpired() {
		return
	}
	state.lockApplication()
}

// settingsAppLockIdleLabel is the settings page label for an idle threshold.
func (state *State) settingsAppLockIdleLabel(value time.Duration) string {
	if value == 0 {
		return state.messages.AppLock.IdleNever
	}
	return fmt.Sprintf(state.messages.AppLock.IdleMinutesFmt, int(value/time.Minute))
}
