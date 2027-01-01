package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// setPairingClock fixes the pairing clock for a test, restoring it after.
func setPairingClock(t *testing.T, now time.Time) {
	t.Helper()
	old := pairingNow
	pairingNow = func() time.Time { return now }
	t.Cleanup(func() { pairingNow = old })
}

// resetPairingCode clears the process-wide pairing code between tests.
func resetPairingCode() {
	pairingNow = time.Now
	pairCodeMu.Lock()
	pairCode = ""
	pairCodeCreated = time.Time{}
	pairCodeFails = 0
	pairCodeMu.Unlock()
}

func newTestConfig(t *testing.T) *Config {
	t.Helper()
	dir := t.TempDir()
	return &Config{
		Port:       28789,
		Token:      "test-master-token-abcdef",
		DataDir:    dir,
		ConfigPath: filepath.Join(dir, "config.json"),
	}
}

func TestGeneratePairingCodeFormat(t *testing.T) {
	resetPairingCode()
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		code := GeneratePairingCode()
		if len(code) != PairCodeLen {
			t.Fatalf("code length %d, want %d (%q)", len(code), PairCodeLen, code)
		}
		for _, ch := range code {
			if !strings.ContainsRune(PairCodeChars, ch) {
				t.Fatalf("code %q contains char %q outside the alphabet", code, ch)
			}
		}
		if seen[code] {
			t.Fatalf("duplicate code generated: %q", code)
		}
		seen[code] = true
	}
}

func TestPairingCodeSingleUse(t *testing.T) {
	resetPairingCode()
	code := GeneratePairingCode()
	if !ValidatePairingCode(code) {
		t.Fatal("fresh code rejected")
	}
	if ValidatePairingCode(code) {
		t.Fatal("consumed code accepted a second time (replay)")
	}
}

func TestPairingCodeExpiry(t *testing.T) {
	resetPairingCode()
	base := time.Now()
	setPairingClock(t, base)
	code := GeneratePairingCode()
	setPairingClock(t, base.Add(PairCodeTTL+time.Minute))
	if ValidatePairingCode(code) {
		t.Fatal("expired code accepted")
	}
}

func TestPairingCodeWrongCode(t *testing.T) {
	resetPairingCode()
	GeneratePairingCode()
	if ValidatePairingCode("ABCDEFGH") {
		t.Fatal("wrong code accepted")
	}
	// A wrong guess must not void the real code.
	if !ValidatePairingCode(GetOrCreatePairingCode()) {
		t.Fatal("real code rejected after one wrong guess")
	}
}

func TestPairingCodeFiveFailsVoid(t *testing.T) {
	resetPairingCode()
	code := GeneratePairingCode()
	for i := 0; i < PairMaxFails; i++ {
		if ValidatePairingCode("ABCDEFGH") {
			t.Fatal("wrong code accepted")
		}
	}
	if ValidatePairingCode(code) {
		t.Fatal("code still valid after 5 failures")
	}
}

func TestPairingCodeNewInvalidatesOld(t *testing.T) {
	resetPairingCode()
	old := GeneratePairingCode()
	GeneratePairingCode()
	if ValidatePairingCode(old) {
		t.Fatal("old code still valid after a new one was generated")
	}
}

func TestIssueAndValidateDeviceToken(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	cred, err := cfg.IssueDeviceToken("test-agent")
	if err != nil {
		t.Fatalf("issue failed: %v", err)
	}
	if cred.Token == "" || cred.Token == cfg.Token {
		t.Fatal("issued credential is empty or equals the master token")
	}
	if !cfg.IsValidDeviceToken(cred.Token) {
		t.Fatal("freshly issued device token rejected")
	}
	if cfg.IsValidDeviceToken("not-a-real-token") {
		t.Fatal("bogus device token accepted")
	}
	// The master token still authenticates (existing remote scripts
	// keep working).
	if !constantTimeEqual(cfg.Token, "test-master-token-abcdef") {
		t.Fatal("master token changed unexpectedly")
	}
}

func TestDeviceTokenExpiry(t *testing.T) {
	resetPairingCode()
	base := time.Now()
	setPairingClock(t, base)
	cfg := newTestConfig(t)
	cred, err := cfg.IssueDeviceToken("test-agent")
	if err != nil {
		t.Fatalf("issue failed: %v", err)
	}
	setPairingClock(t, base.Add(time.Duration(DeviceExpiryDays+1)*24*time.Hour))
	if cfg.IsValidDeviceToken(cred.Token) {
		t.Fatal("expired device token accepted")
	}
}

func TestRevokeDevice(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	a, err := cfg.IssueDeviceToken("agent-a")
	if err != nil {
		t.Fatalf("issue a failed: %v", err)
	}
	b, err := cfg.IssueDeviceToken("agent-b")
	if err != nil {
		t.Fatalf("issue b failed: %v", err)
	}
	if !cfg.RevokePairedDevice(a.ID) {
		t.Fatal("revoke returned false for a known device")
	}
	if cfg.IsValidDeviceToken(a.Token) {
		t.Fatal("revoked device token still accepted")
	}
	if !cfg.IsValidDeviceToken(b.Token) {
		t.Fatal("unrelated device token broke after revoking another")
	}
	// Listing never exposes token plaintext.
	for _, v := range cfg.ListPairedDevices() {
		if v.Device != "agent-b" {
			t.Fatalf("unexpected listed device %q", v.Device)
		}
		if v.RemainingDays <= 0 || v.RemainingDays > DeviceExpiryDays {
			t.Fatalf("remaining days %d out of range", v.RemainingDays)
		}
	}
	if cfg.RevokePairedDevice("no-such-id") {
		t.Fatal("revoke returned true for an unknown id")
	}
}

func TestDeviceListCap(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	for i := 0; i < MaxDevices+3; i++ {
		if _, err := cfg.IssueDeviceToken("agent"); err != nil {
			t.Fatalf("issue %d failed: %v", i, err)
		}
	}
	if n := len(cfg.ListPairedDevices()); n != MaxDevices {
		t.Fatalf("stored devices = %d, want cap %d", n, MaxDevices)
	}
}

func TestRotateClearsDevices(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	cred, err := cfg.IssueDeviceToken("test-agent")
	if err != nil {
		t.Fatalf("issue failed: %v", err)
	}
	if _, err := RegenerateToken(cfg); err != nil {
		t.Fatalf("rotate failed: %v", err)
	}
	if cfg.IsValidDeviceToken(cred.Token) {
		t.Fatal("device token survived master token rotation")
	}
	if len(cfg.ListPairedDevices()) != 0 {
		t.Fatal("device list not empty after rotation")
	}
}

// TestRotateInvalidatesPairingCode covers the 2026-11-29 #3 follow-up:
// a pairing code handed out before rotation must not mint a device
// credential under the new master token.
func TestRotateInvalidatesPairingCode(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	code := GeneratePairingCode()
	if PairingCodeRemaining() <= 0 {
		t.Fatal("no pending pairing code before rotation")
	}
	if _, err := RegenerateToken(cfg); err != nil {
		t.Fatalf("rotate failed: %v", err)
	}
	if ValidatePairingCode(code) {
		t.Fatal("pairing code issued before rotation still validates")
	}
	if PairingCodeRemaining() > 0 {
		t.Fatal("pairing code still pending after rotation")
	}
}

// TestRevokeDeviceSaveFailure covers the 2026-11-29 #3 follow-up:
// when the config cannot be saved, revoke must report failure and
// the credential must stay valid (previously it returned true and
// the credential silently came back after a restart).
func TestRevokeDeviceSaveFailure(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	cred, err := cfg.IssueDeviceToken("agent-a")
	if err != nil {
		t.Fatalf("issue failed: %v", err)
	}
	// Point the config at a directory so every Save fails.
	origPath := cfg.ConfigPath
	cfg.ConfigPath = t.TempDir()
	if cfg.RevokePairedDevice(cred.ID) {
		t.Fatal("revoke returned true despite config save failure")
	}
	if !cfg.IsValidDeviceToken(cred.Token) {
		t.Fatal("credential lost from memory even though the revoke was not saved")
	}
	// The on-disk config still holds the device: a restart must not
	// resurrect a credential the user thought was revoked — here the
	// revoke never landed, so the file must still contain it.
	data, err := os.ReadFile(origPath)
	if err != nil {
		t.Fatalf("read saved config: %v", err)
	}
	if !strings.Contains(string(data), cred.ID) {
		t.Fatal("saved config lost the device even though the revoke failed")
	}
}

func TestQRConnectTextNoMasterToken(t *testing.T) {
	fakeMaster := "FAKEMASTERTOKEN1234567890abcdef"
	text := qrConnectText("100.99.88.77", 28789, "ABCDEFGH")
	if strings.Contains(text, fakeMaster) {
		t.Fatal("QR text contains the master token")
	}
	if strings.Contains(text, "Token：") {
		t.Fatal("QR text still carries a token field")
	}
	for _, want := range []string{"http://100.99.88.77:28789", "ABCDEFGH", "POST /pair"} {
		if !strings.Contains(text, want) {
			t.Errorf("QR text missing %q", want)
		}
	}
}

// TestHandlePairEndToEnd drives POST /pair through the real mux: no
// auth needed to pair, the issued token then authenticates /status.
func TestHandlePairEndToEnd(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	srv := NewServer(cfg, NewCardStoreOrEmpty(filepath.Join(t.TempDir(), "cards.json")))
	h := srv.Handler()

	code := GeneratePairingCode()
	body, _ := json.Marshal(map[string]string{"code": code, "device": "e2e-agent"})
	req := httptest.NewRequest(http.MethodPost, "/pair", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair status = %d, want 200", rec.Code)
	}
	var pr struct {
		OK            bool   `json:"ok"`
		Token         string `json:"token"`
		ExpiresInDays int    `json:"expires_in_days"`
		Device        string `json:"device"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pr); err != nil {
		t.Fatalf("pair response not JSON: %v", err)
	}
	if !pr.OK || pr.Token == "" || pr.ExpiresInDays != DeviceExpiryDays || pr.Device != "e2e-agent" {
		t.Fatalf("unexpected pair response: %+v", pr)
	}
	// The same code must not pair twice.
	req2 := httptest.NewRequest(http.MethodPost, "/pair", bytes.NewReader(body))
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	var pr2 struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(rec2.Body.Bytes(), &pr2)
	if pr2.OK || pr2.Error != "invalid_code" {
		t.Fatalf("reused code response = %+v, want invalid_code", pr2)
	}
	// The issued device token authenticates /status; a bogus one does not.
	req3 := httptest.NewRequest(http.MethodGet, "/status", nil)
	req3.Header.Set("X-Token", pr.Token)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("status with device token = %d, want 200", rec3.Code)
	}
	req4 := httptest.NewRequest(http.MethodGet, "/status", nil)
	req4.Header.Set("X-Token", "bogus-token")
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, req4)
	if rec4.Code != http.StatusUnauthorized {
		t.Fatalf("status with bogus token = %d, want 401", rec4.Code)
	}
	// The master token still authenticates /status too.
	req5 := httptest.NewRequest(http.MethodGet, "/status", nil)
	req5.Header.Set("X-Token", cfg.Token)
	rec5 := httptest.NewRecorder()
	h.ServeHTTP(rec5, req5)
	if rec5.Code != http.StatusOK {
		t.Fatalf("status with master token = %d, want 200", rec5.Code)
	}
}

// TestPairRaceWithRotate covers the Issue #8 (2026-12-10) follow-up:
// a redemption racing master-token rotation. The redemption is paused
// between code validation and credential issuance; rotation attempted
// in that window must not leave the minted credential valid.
// Before the fix the rotation cleared the (still empty) list first
// and the redemption then persisted a credential under the old token
// generation; after the fix the rotation waits on the lifecycle lock
// and clears the credential the redemption just issued.
func TestPairRaceWithRotate(t *testing.T) {
	resetPairingCode()
	cfg := newTestConfig(t)
	code := GeneratePairingCode()

	entered := make(chan struct{})
	release := make(chan struct{})
	oldHook := pairTestPauseBeforeIssue
	pairTestPauseBeforeIssue = func() {
		close(entered)
		<-release
	}
	t.Cleanup(func() { pairTestPauseBeforeIssue = oldHook })

	type redeemResult struct {
		cred PairedDevice
		err  error
	}
	resCh := make(chan redeemResult, 1)
	go func() {
		cred, err := redeemPairingCode(cfg, code, "RaceAgent")
		resCh <- redeemResult{cred, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("redemption did not reach the pre-issue pause")
	}
	rotateDone := make(chan error, 1)
	go func() {
		_, err := RegenerateToken(cfg)
		rotateDone <- err
	}()
	// Let the rotation attempt to enter (blocked by the lifecycle
	// lock once fixed) before releasing the redemption.
	time.Sleep(500 * time.Millisecond)
	close(release)

	// Both sides must finish before asserting: the rotation's clear
	// only lands after the redemption releases the lifecycle lock,
	// so checking the credential before the rotation completes
	// would race the clear itself.
	select {
	case err := <-rotateDone:
		if err != nil {
			t.Fatalf("rotate failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("rotation did not finish (deadlock?)")
	}
	select {
	case r := <-resCh:
		if r.err != nil {
			t.Fatalf("redeem failed: %v", r.err)
		}
		if cfg.IsValidDeviceToken(r.cred.Token) {
			t.Fatal("credential redeemed mid-rotation is still valid after rotation")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("redemption did not finish (deadlock?)")
	}
	if len(cfg.ListPairedDevices()) != 0 {
		t.Fatal("device list not empty after rotation")
	}
}
