package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Load reads environment variables in addition to the file. Isolate those
// variables so developer and CI machine settings never affect the tests.
func isolateConfigEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"TD_AGENT_CONFIG", "TD_AGENT_HOST", "TD_AGENT_PORT", "TD_AGENT_DATA_DIR",
	} {
		t.Setenv(name, "")
	}
}

func writeConfig(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDefault(t *testing.T) {
	cfg := Default()
	if cfg.Addr() != "127.0.0.1:8750" {
		t.Fatalf("default address = %q, want 127.0.0.1:8750", cfg.Addr())
	}
	if cfg.DataDir == "" {
		t.Fatal("default data directory is empty")
	}
	if want := filepath.Join(cfg.DataDir, "metadata.db"); cfg.DatabasePath != want {
		t.Errorf("database path = %q, want %q", cfg.DatabasePath, want)
	}
	if want := filepath.Join(cfg.DataDir, "telegram.session"); cfg.Telegram.SessionPath != want {
		t.Errorf("session path = %q, want %q", cfg.Telegram.SessionPath, want)
	}
	if cfg.ShutdownTimeout != 5*time.Second || cfg.Cache.Mode != "smart" ||
		cfg.Cache.MaxBytes != 5*1024*1024*1024 || cfg.Auth.Mode != "open" {
		t.Errorf("unexpected runtime defaults: %+v", cfg)
	}
}

func TestLoadValidConfig(t *testing.T) {
	isolateConfigEnv(t)
	path := writeConfig(t, `{
		"host": "192.0.2.10",
		"port": 9000,
		"pwa_dir": "test-pwa",
		"cache": {"mode": "mirror", "max_bytes": 4096},
		"auth": {"mode": "basic", "username": "test-user"}
	}`)

	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	want := Default()
	want.Host = "192.0.2.10"
	want.Port = 9000
	want.PWADir = "test-pwa"
	want.Cache = CacheConfig{Mode: "mirror", MaxBytes: 4096}
	want.Auth = AuthConfig{Mode: "basic", Username: "test-user"}
	if cfg != want {
		t.Errorf("config = %+v, want %+v", cfg, want)
	}
}

func TestLoadMissingFields(t *testing.T) {
	isolateConfigEnv(t)
	for _, tc := range []struct {
		name string
		json string
	}{
		{"empty file object", "{}"},
		{"partial nested object", `{"cache":{"mode":"smart"},"auth":{}}`},
		{"explicit zero values", `{"host":"","port":0,"cache":{"max_bytes":-1},"auth":{"mode":""}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(writeConfig(t, tc.json))
			if err != nil {
				t.Fatal(err)
			}
			if want := Default(); cfg != want {
				t.Errorf("config = %+v, want normalized defaults %+v", cfg, want)
			}
		})
	}
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if want := Default(); cfg != want {
		t.Errorf("config without file = %+v, want %+v", cfg, want)
	}
}

func TestLoadEnvironmentOverrides(t *testing.T) {
	isolateConfigEnv(t)
	path := writeConfig(t, `{
		"host":"192.0.2.10", "port":9000, "database_path":"",
		"telegram":{"session_path":""}
	}`)
	t.Setenv("TD_AGENT_CONFIG", path)
	t.Setenv("TD_AGENT_HOST", "127.0.0.2")
	t.Setenv("TD_AGENT_PORT", "9010")
	dataDir := t.TempDir()
	t.Setenv("TD_AGENT_DATA_DIR", dataDir)

	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Addr() != "127.0.0.2:9010" || cfg.DataDir != dataDir {
		t.Errorf("environment overrides not applied: %+v", cfg)
	}
	if want := filepath.Join(dataDir, "metadata.db"); cfg.DatabasePath != want {
		t.Errorf("database path = %q, want %q", cfg.DatabasePath, want)
	}
	if want := filepath.Join(dataDir, "telegram.session"); cfg.Telegram.SessionPath != want {
		t.Errorf("session path = %q, want %q", cfg.Telegram.SessionPath, want)
	}

	// An invalid environment port must not discard the valid port from
	// the selected config file. An explicit config path takes priority
	// over TD_AGENT_CONFIG.
	t.Setenv("TD_AGENT_PORT", "not-a-number")
	cfg, err = Load(writeConfig(t, `{"port":9020}`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 9020 {
		t.Errorf("port = %d, want 9020", cfg.Port)
	}
}

func TestLoadInvalidConfig(t *testing.T) {
	isolateConfigEnv(t)
	for _, tc := range []struct {
		name string
		json string
	}{
		{"malformed JSON", `{"port":`},
		{"wrong field type", `{"port":"not-a-number"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Load(writeConfig(t, tc.json)); err == nil {
				t.Fatal("Load succeeded with invalid configuration")
			}
		})
	}

	_, err := Load(filepath.Join(t.TempDir(), "missing.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Load missing file error = %v, want fs.ErrNotExist", err)
	}
}
