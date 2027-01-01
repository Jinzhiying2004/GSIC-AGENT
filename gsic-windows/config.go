package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultPort matches the Android GSIC agent port so the same remote
// tooling works for both. Set GSIC_PORT or -port to change it
// (28790 is the suggested alternate when both run on one machine).
const DefaultPort = 28789

// Config is the runtime configuration. The token is never hard-coded:
// flag > GSIC_TOKEN env > config file > auto-generated and saved.
type Config struct {
	// mu serializes field writes against Save's reads (Issue #8,
	// 2026-12-10: -race caught RegenerateToken writing Token while
	// IssueDeviceToken's Save read it). All field writes outside
	// startup Load must go through mutate; Save holds mu while
	// marshaling. Lock order: pairLifecycleMu -> pairedMu -> mu,
	// never the reverse (mutate never calls into pairing code, and
	// Save never takes the pairing locks).
	mu                 sync.Mutex
	Port               int       `json:"port"`
	Token              string    `json:"token"`
	AutoUpdate         bool      `json:"auto_update"`
	AutoInstallUpdates bool      `json:"auto_install_updates"`
	UpdateChannel      string    `json:"update_channel"`
	UpdateSource       string    `json:"update_source"`
	LastUpdateCheck    time.Time `json:"last_update_check"`
	// TailscaleAuthKey is a Tailscale auth key (tskey-auth-...) used to
	// join the tailnet without interactive browser login. Needed on
	// machines that cannot reach the login page (e.g. no foreign
	// network for the Google sign-in): generate the key in the
	// Tailscale admin console (Settings -> Keys) on a machine that can
	// reach it, then paste it here / in the GUI / via
	// POST /tailscale/authkey. It is a secret like the token: stored in
	// config.json (0600), never logged, never sent in any response.
	// Empty means interactive login (the login URL flow). An existing
	// logged-in node ignores it; it only takes effect on first join.
	TailscaleAuthKey string `json:"tailscale_auth_key,omitempty"`
	// AllowLAN re-opens the plain HTTP listener on all interfaces
	// (Issue #2: default false — loopback only, remote access goes
	// through the built-in Tailscale node, like Android GSIC).
	AllowLAN bool `json:"allow_lan"`
	// KeepAwakePulse enables the once-a-minute activity pulse while a
	// task session is active (Issue #7: a headers-only HTTPS GET plus
	// a synthetic input event; no screen capture, nothing uploaded).
	// Default true; the settings tab can turn it off.
	KeepAwakePulse bool `json:"keep_awake_pulse"`
	// PairedDevices holds issued device credentials (Issue #3): each
	// paired agent gets its own token, valid 30 days, revocable per
	// device. Stored in config.json (0600) like the master token.
	PairedDevices  []PairedDevice `json:"paired_devices,omitempty"`
	DataDir        string         `json:"-"`
	ConfigPath     string         `json:"-"`
	CardsPath      string         `json:"-"`
	LogPath        string         `json:"-"`
	TokenGenerated bool           `json:"-"`
}

type configFile struct {
	Port               int            `json:"port"`
	Token              string         `json:"token"`
	AutoUpdate         *bool          `json:"auto_update,omitempty"`
	AutoInstallUpdates *bool          `json:"auto_install_updates,omitempty"`
	UpdateChannel      string         `json:"update_channel,omitempty"`
	UpdateSource       string         `json:"update_source,omitempty"`
	LastUpdateCheck    time.Time      `json:"last_update_check,omitempty"`
	AllowLAN           *bool          `json:"allow_lan,omitempty"`
	KeepAwakePulse     *bool          `json:"keep_awake_pulse,omitempty"`
	TailscaleAuthKey   string         `json:"tailscale_auth_key,omitempty"`
	PairedDevices      []PairedDevice `json:"paired_devices,omitempty"`
}

// DefaultDataDir returns %APPDATA%\GSIC on Windows and
// ~/.config/gsic elsewhere (used by the Linux smoke-test build).
func DefaultDataDir() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".config")
	}
	return filepath.Join(dir, "GSIC")
}

// LoadConfig resolves port/token/data-dir from flags, env and file.
func LoadConfig(flagPort int, flagToken, flagDataDir string) (*Config, error) {
	cfg := &Config{Port: DefaultPort, AutoUpdate: true, AutoInstallUpdates: true, UpdateChannel: "stable", KeepAwakePulse: true}

	if flagDataDir != "" {
		cfg.DataDir = flagDataDir
	} else if v := os.Getenv("GSIC_DATA_DIR"); v != "" {
		cfg.DataDir = v
	} else {
		cfg.DataDir = DefaultDataDir()
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create data dir: %w", err)
	}
	cfg.ConfigPath = filepath.Join(cfg.DataDir, "config.json")
	cfg.CardsPath = filepath.Join(cfg.DataDir, "skill_cards.json")
	cfg.LogPath = filepath.Join(cfg.DataDir, "gsic.log")

	// 1. config file (lowest priority of the persistent sources)
	var fileCfg configFile
	if data, err := os.ReadFile(cfg.ConfigPath); err == nil {
		_ = json.Unmarshal(data, &fileCfg)
		if fileCfg.Port != 0 {
			cfg.Port = fileCfg.Port
		}
		cfg.Token = fileCfg.Token
		if fileCfg.AutoUpdate != nil {
			cfg.AutoUpdate = *fileCfg.AutoUpdate
		}
		if fileCfg.AutoInstallUpdates != nil {
			cfg.AutoInstallUpdates = *fileCfg.AutoInstallUpdates
		}
		if fileCfg.UpdateChannel != "" {
			cfg.UpdateChannel = fileCfg.UpdateChannel
		}
		if fileCfg.UpdateSource != "" {
			cfg.UpdateSource = fileCfg.UpdateSource
		}
		cfg.LastUpdateCheck = fileCfg.LastUpdateCheck
		if fileCfg.AllowLAN != nil {
			cfg.AllowLAN = *fileCfg.AllowLAN
		}
		if fileCfg.KeepAwakePulse != nil {
			cfg.KeepAwakePulse = *fileCfg.KeepAwakePulse
		}
		cfg.TailscaleAuthKey = fileCfg.TailscaleAuthKey
		cfg.PairedDevices = fileCfg.PairedDevices
	}

	// 2. env
	if v := os.Getenv("GSIC_PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p > 0 && p < 65536 {
			cfg.Port = p
		}
	}
	if v := os.Getenv("GSIC_TOKEN"); v != "" {
		cfg.Token = v
	}
	if v := os.Getenv("GSIC_TAILSCALE_AUTHKEY"); v != "" {
		cfg.TailscaleAuthKey = strings.TrimSpace(v)
	}

	// 3. flags (highest)
	if flagPort != 0 {
		cfg.Port = flagPort
	}
	if flagToken != "" {
		cfg.Token = flagToken
	}

	// 4. generate when nothing configured, and persist it.
	if cfg.Token == "" {
		tok, err := GenerateToken()
		if err != nil {
			return nil, fmt.Errorf("generate token: %w", err)
		}
		cfg.Token = tok
		cfg.TokenGenerated = true
		if err := cfg.Save(); err != nil {
			return nil, fmt.Errorf("save generated token: %w", err)
		}
	}
	return cfg, nil
}

// mutate applies fn to the config while holding the save mutex, so a
// field write can never race Config.Save reading the same field.
// fn must not call Save (it would deadlock) — set the fields here,
// then call Save after mutate returns.
func (c *Config) mutate(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fn()
}

// Save persists port + token + update settings to config.json (0600).
func (c *Config) Save() error {
	c.mu.Lock()
	auto := c.AutoUpdate
	autoInstall := c.AutoInstallUpdates
	allowLAN := c.AllowLAN
	keepAwakePulse := c.KeepAwakePulse
	data, err := json.MarshalIndent(configFile{
		Port:               c.Port,
		Token:              c.Token,
		AutoUpdate:         &auto,
		AutoInstallUpdates: &autoInstall,
		UpdateChannel:      c.UpdateChannel,
		UpdateSource:       c.UpdateSource,
		LastUpdateCheck:    c.LastUpdateCheck,
		AllowLAN:           &allowLAN,
		KeepAwakePulse:     &keepAwakePulse,
		TailscaleAuthKey:   c.TailscaleAuthKey,
		PairedDevices:      c.PairedDevices,
	}, "", "  ")
	c.mu.Unlock()
	if err != nil {
		return err
	}
	return os.WriteFile(c.ConfigPath, data, 0o600)
}

// RegenerateToken creates a fresh token, saves it, and returns it.
// All paired-device credentials are voided at the same time (Issue #3:
// a rotation means the old master token is no longer trusted, so the
// credentials issued under it must not survive either).
func RegenerateToken(cfg *Config) (string, error) {
	tok, err := GenerateToken()
	if err != nil {
		return "", err
	}
	// Issue #8: the token write must not race Config.Save reading it
	// on another goroutine (e.g. a pairing redemption in flight).
	cfg.mutate(func() { cfg.Token = tok })
	// Issue #3 (2026-11-29 follow-up): rotation must also void any
	// pending pairing code handed out under the old token.
	// Issue #8: clearing devices and voiding the code must be one
	// atomic step — separate calls leave a window for a redemption
	// to mint a credential after the clear.
	revokePairingForMasterTokenChange(cfg)
	if err := cfg.Save(); err != nil {
		return "", err
	}
	return tok, nil
}

// GenerateToken returns a 32-byte random hex token.
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
