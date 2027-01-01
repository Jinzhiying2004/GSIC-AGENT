//go:build windows

package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// resetKeepAwake restores the package-wide keep-awake state between tests.
func resetKeepAwake() {
	keepAwakeMu.Lock()
	keepAwakeOn = false
	keepAwakeLast = time.Time{}
	keepAwakePulseEnabled = true
	keepAwakeMu.Unlock()
	atomic.StoreInt32(&tasksRunning, 0)
	pulseMu.Lock()
	pulseAttempts, pulseNetOK, pulseNetFail = 0, 0, 0
	pulseLast = time.Time{}
	pulseLastErr = ""
	pulseMu.Unlock()
}

// TestLongTaskHoldsWakeLock is the regression test for Issue #5:
// a task running longer than 10 minutes must keep the wake lock for
// its whole duration, and after it finishes the lock must be held for
// a full 10 minutes of idle — not released on the watchdog's next tick.
func TestLongTaskHoldsWakeLock(t *testing.T) {
	resetKeepAwake()
	now := time.Now()

	// A task starts, then runs for 11 minutes.
	NoteTaskActivity()
	keepAwakeMu.Lock()
	keepAwakeLast = now.Add(-11 * time.Minute)
	keepAwakeMu.Unlock()
	if keepAwakeShouldRelease(now) {
		t.Fatal("wake lock released while a task is still running")
	}

	// The long task finishes now: the 10-minute idle hold restarts
	// from this moment (Issue #5 follow-up comment).
	NoteTaskDone()
	if got := atomic.LoadInt32(&tasksRunning); got != 0 {
		t.Fatalf("tasksRunning = %d after last task finished, want 0", got)
	}
	if keepAwakeShouldRelease(now) {
		t.Fatal("wake lock released immediately after a long task finished; want a full 10-minute idle hold")
	}
	if keepAwakeShouldRelease(now.Add(9*time.Minute + 59*time.Second)) {
		t.Fatal("wake lock released before 10 minutes of idle after task completion")
	}
	if !keepAwakeShouldRelease(now.Add(10 * time.Minute)) {
		t.Fatal("wake lock not released after 10 minutes of idle following task completion")
	}
}

// TestNoteTaskDoneClampsCounter guards against an unbalanced
// NoteTaskDone call driving the counter negative (which would make
// keepAwakeShouldRelease think no task is running while one is).
func TestNoteTaskDoneClampsCounter(t *testing.T) {
	resetKeepAwake()
	NoteTaskDone()
	if got := atomic.LoadInt32(&tasksRunning); got != 0 {
		t.Fatalf("tasksRunning = %d after unbalanced NoteTaskDone, want 0", got)
	}
}

// TestActivityPulseCountsSeparately checks Issue #7's status split:
// attempts, network successes and network failures are counted
// separately, so a failed pulse never looks like successful activity.
func TestActivityPulseCountsSeparately(t *testing.T) {
	resetKeepAwake()
	oldURL := keepAwakePulseURL
	oldClient := pulseHTTPClient
	defer func() {
		keepAwakePulseURL = oldURL
		pulseHTTPClient = oldClient
	}()

	// Success path: local test server answers the headers-only GET.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	keepAwakePulseURL = srv.URL
	pulseHTTPClient = srv.Client()

	activityPulse()
	attempts, ok, fail, last, lastErr := KeepAwakePulseStats()
	if attempts != 1 || ok != 1 || fail != 0 {
		t.Fatalf("after successful pulse: attempts=%d ok=%d fail=%d, want 1/1/0", attempts, ok, fail)
	}
	if last.IsZero() || lastErr != "" {
		t.Fatalf("after successful pulse: last=%v lastErr=%q, want non-zero time and empty error", last, lastErr)
	}

	// Non-2xx path: the target answered but with an error status; that
	// is a failed pulse, not a successful one (Issue #7 follow-up,
	// 2026-12-05 review).
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})
	activityPulse()
	attempts, ok, fail, _, lastErr = KeepAwakePulseStats()
	if attempts != 2 || ok != 1 || fail != 1 {
		t.Fatalf("after non-2xx pulse: attempts=%d ok=%d fail=%d, want 2/1/1", attempts, ok, fail)
	}
	if lastErr == "" {
		t.Fatal("after non-2xx pulse: lastErr is empty, want the HTTP status")
	}

	// Failure path: server gone, the GET must fail and be counted.
	srv.Close()
	activityPulse()
	attempts, ok, fail, _, lastErr = KeepAwakePulseStats()
	if attempts != 3 || ok != 1 || fail != 2 {
		t.Fatalf("after failed pulse: attempts=%d ok=%d fail=%d, want 3/1/2", attempts, ok, fail)
	}
	if lastErr == "" {
		t.Fatal("after failed pulse: lastErr is empty, want the network error")
	}
}

// TestKeepAwakePulseToggle checks the Issue #7 control: the pulse can
// be switched off and back on at runtime.
func TestKeepAwakePulseToggle(t *testing.T) {
	resetKeepAwake()
	if !KeepAwakePulseEnabled() {
		t.Fatal("pulse should be enabled by default")
	}
	SetKeepAwakePulseEnabled(false)
	if KeepAwakePulseEnabled() {
		t.Fatal("pulse still enabled after SetKeepAwakePulseEnabled(false)")
	}
	SetKeepAwakePulseEnabled(true)
	if !KeepAwakePulseEnabled() {
		t.Fatal("pulse still disabled after SetKeepAwakePulseEnabled(true)")
	}
}
