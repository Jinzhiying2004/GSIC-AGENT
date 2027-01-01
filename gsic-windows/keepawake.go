//go:build windows

package main

import (
	"crypto/tls"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

// Keep-awake: while GSIC is running tasks, the PC must not sleep;
// when GSIC has been idle for 10 minutes, the PC may sleep again
// (the cloud desktop is pay-per-use, so idle sleep is wanted).
//
// The Wuying cloud platform suspends the VM from the hypervisor after
// ~10 minutes of *platform* idle, and Windows-side signals do not stop
// it. What the platform actually counts is real VM activity (network
// I/O + CPU work), proven two ways:
//   - Muse polling GSIC every few minutes kept the VM awake for over
//     an hour (inbound HTTP + screenshot CPU work).
//   - Tencent WorkBuddy running a background task kept the VM awake
//     overnight (outbound network + sustained CPU).
// Synthetic input does NOT reset it: SetThreadExecutionState and
// SendInput mouse pokes (v4.43/v4.44/v4.45) all failed, the VM still
// slept 10 minutes after wake.
//
// While a task session is active the watchdog fires a real activity
// pulse every minute: a lightweight HTTPS GET (outbound network I/O),
// plus the old input poke and execution-state lock as secondary
// signals (they still help Windows-level idle). The pulse is
// best-effort: any step may fail and the rest still runs.
//
// Issue #7: the pulse used to capture the full screen as well. That
// step is gone — no screen content is captured, nothing is uploaded,
// and the only network step is a headers-only GET to the target below.
// The behavior, target and on/off control are visible in the GUI
// (status tab + settings tab), in /status, and in the README. Attempts
// and successes are counted separately, so a failed pulse never looks
// like successful activity.
//
// Honest status (2026-11-28): the pulse alone did NOT hold the VM
// awake in a 15-minute no-probe test (7 pulses fired, the VM still
// slept ~10 minutes after wake). The only method proven that day is a
// foreground desktop session. The pulse stays as a best-effort signal,
// not a guarantee.

// Execution-state flags (kernel32 SetThreadExecutionState).
const (
	esContinuous       = 0x80000000
	esSystemRequired   = 0x00000001
	esAwayModeRequired = 0x00000040
)

const keepAwakeIdleTimeout = 10 * time.Minute
const keepAwakePulseInterval = 60 * time.Second

// Network endpoint for the pulse's outbound activity. microsoft.com is
// reachable from the cloud desktop (verified 2026-11-28); the request
// only fetches headers, it never downloads the page. A var (not const)
// so tests can point it at a local server.
var keepAwakePulseURL = "https://www.microsoft.com/"

var (
	keepAwakeMu   sync.Mutex
	keepAwakeOn   bool
	keepAwakeLast time.Time
	// keepAwakePulseEnabled controls the activity pulse (default true;
	// config keep_awake_pulse / settings tab can turn it off). The
	// execution-state lock while tasks run is unaffected.
	keepAwakePulseEnabled = true
	// tasksRunning counts /task and /shell handlers currently executing.
	tasksRunning int32
	// Pulse counters (for /status and the GUI). Attempts and outcomes
	// are separate: a failed pulse must not look like activity.
	pulseMu       sync.Mutex
	pulseAttempts int64
	pulseNetOK    int64
	pulseNetFail  int64
	pulseLast     time.Time
	pulseLastErr  string
)

var pulseHTTPClient = &http.Client{
	Timeout: 5 * time.Second,
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
	},
}

func keepAwakeAcquire() {
	_, _, _ = procSetThreadExecutionState.Call(
		uintptr(esContinuous | esSystemRequired | esAwayModeRequired))
}

func keepAwakeRelease() {
	_, _, _ = procSetThreadExecutionState.Call(uintptr(esContinuous))
}

// pokeInput moves the cursor 1 pixel and back via SendInput, so it is a
// real input event. It must be SendInput, not SetCursorPos:
// SetCursorPos only moves the cursor and does NOT update the system's
// last-input time. On its own it does not reset the cloud platform's
// idle timer (v4.43/v4.44/v4.45), so it is only a secondary signal now;
// the activity pulse below does the real work.
func pokeInput() {
	_ = sendInputs([]winInput{
		newMouseInputRel(mouseMove, 1, 0),
		newMouseInputRel(mouseMove, -1, 0),
	})
}

// newMouseInputRel builds a relative mouse-move input (dx, dy in pixels).
func newMouseInputRel(flags uint32, dx, dy int32) winInput {
	in := newMouseInput(flags, 0)
	mi := (*winMouseInput)(unsafe.Pointer(&in.U[0]))
	mi.Dx = dx
	mi.Dy = dy
	return in
}

// activityPulse generates real VM activity so the cloud platform's idle
// timer resets: a lightweight HTTPS GET (outbound network, headers
// only) plus a synthetic input event. Best-effort: failures are
// counted and logged, never fatal. No screen content is captured and
// nothing is uploaded (Issue #7).
func activityPulse() {
	pulseMu.Lock()
	pulseAttempts++
	pulseMu.Unlock()

	// Outbound network I/O: fetch headers only, never the body.
	// Network success means an HTTP 2xx response, not merely "the
	// request did not fail at the transport layer" (Issue #7
	// follow-up, 2026-12-05 review): a 403/500 from the target is a
	// failed pulse, not proof of activity.
	resp, err := pulseHTTPClient.Get(keepAwakePulseURL)
	pulseMu.Lock()
	if err != nil {
		pulseNetFail++
		pulseLastErr = err.Error()
		Logf("keep-awake pulse: network GET failed (%v)", err)
	} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Body.Close()
		pulseNetFail++
		pulseLastErr = fmt.Sprintf("HTTP %s", resp.Status)
		Logf("keep-awake pulse: network GET returned %s", resp.Status)
	} else {
		resp.Body.Close()
		pulseNetOK++
		pulseLastErr = ""
	}
	pulseLast = time.Now()
	pulseMu.Unlock()

	// Secondary signal: synthetic input + execution state.
	pokeInput()
}

// NoteTaskActivity records that GSIC just started work (a /task or
// /shell call). It acquires the wake lock if needed and (re)starts the
// idle watchdog. Pair with NoteTaskDone (defer) so a long-running task
// keeps the session active for its whole duration, not just 10 minutes
// after the call arrived.
func NoteTaskActivity() {
	atomic.AddInt32(&tasksRunning, 1)
	keepAwakeMu.Lock()
	keepAwakeLast = time.Now()
	if !keepAwakeOn {
		keepAwakeOn = true
		keepAwakeAcquire()
		go keepAwakeWatchdog()
	}
	keepAwakeMu.Unlock()
}

// NoteTaskDone records that a /task or /shell call finished. When the
// last active task finishes, the 10-minute idle hold restarts from
// this moment (Issue #5 follow-up): without the reset, a task that ran
// longer than 10 minutes would let the watchdog release the hold on
// its next tick instead of holding a full 10 minutes after completion.
func NoteTaskDone() {
	if atomic.AddInt32(&tasksRunning, -1) <= 0 {
		atomic.StoreInt32(&tasksRunning, 0)
		keepAwakeMu.Lock()
		keepAwakeLast = time.Now()
		keepAwakeMu.Unlock()
	}
}

// SetKeepAwakePulseEnabled turns the activity pulse on or off at
// runtime (settings tab / config). The execution-state lock while
// tasks run is unaffected.
func SetKeepAwakePulseEnabled(on bool) {
	keepAwakeMu.Lock()
	keepAwakePulseEnabled = on
	keepAwakeMu.Unlock()
}

// KeepAwakePulseEnabled reports whether the activity pulse is on.
func KeepAwakePulseEnabled() bool {
	keepAwakeMu.Lock()
	defer keepAwakeMu.Unlock()
	return keepAwakePulseEnabled
}

// keepAwakeShouldRelease reports whether the wake lock may be
// released at time now: no task running and idle for 10 minutes.
// Split out of the watchdog so tests can drive it directly.
func keepAwakeShouldRelease(now time.Time) bool {
	keepAwakeMu.Lock()
	defer keepAwakeMu.Unlock()
	return atomic.LoadInt32(&tasksRunning) <= 0 &&
		now.Sub(keepAwakeLast) >= keepAwakeIdleTimeout
}

func keepAwakeWatchdog() {
	t := time.NewTicker(keepAwakePulseInterval)
	defer t.Stop()
	for range t.C {
		if keepAwakeShouldRelease(time.Now()) {
			// No task running and idle for 10 min: allow sleep again.
			keepAwakeMu.Lock()
			keepAwakeOn = false
			keepAwakeMu.Unlock()
			keepAwakeRelease()
			Logf("keep-awake: idle %v, lock released", keepAwakeIdleTimeout)
			return
		}
		// Still in an active work session: fire the activity pulse so
		// the platform idle timer resets, and keep the execution
		// state held.
		if KeepAwakePulseEnabled() {
			activityPulse()
		}
	}
}

// KeepAwakeActive reports whether the wake lock is currently held.
func KeepAwakeActive() bool {
	keepAwakeMu.Lock()
	defer keepAwakeMu.Unlock()
	return keepAwakeOn
}

// KeepAwakePulseStats returns the activity-pulse counters: attempts,
// HTTP 2xx successes, failures, time of the last attempt, and the
// last network error ("" when the last attempt succeeded).
func KeepAwakePulseStats() (attempts, ok, fail int64, last time.Time, lastErr string) {
	pulseMu.Lock()
	defer pulseMu.Unlock()
	return pulseAttempts, pulseNetOK, pulseNetFail, pulseLast, pulseLastErr
}
