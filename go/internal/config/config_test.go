package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeEnvFile(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "config.env")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func clearOOEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "OO_") {
			key := strings.SplitN(kv, "=", 2)[0]
			_ = os.Unsetenv(key)
		}
	}
}

func TestLoadFromDotenv(t *testing.T) {
	clearOOEnv(t)
	p := writeEnvFile(t, `OO_BASE_URL=http://192.0.2.55:5080/
OO_AUTH_MODE=basic
OO_USERNAME=admin
OO_PASSWORD=secret
OO_ORG_ID=system
OO_TIMEOUT_SECONDS=30
OO_VERIFY_SSL=false
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "http://192.0.2.55:5080" {
		t.Errorf("BaseURL = %q (trailing slash not trimmed)", c.BaseURL)
	}
	if c.OrgID != "system" || c.TimeoutSeconds != 30 || c.VerifySSL {
		t.Errorf("unexpected config: %+v", c)
	}
}

func TestLoadDefaultDotenvFile(t *testing.T) {
	clearOOEnv(t)
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.WriteFile(".env", []byte("OO_BASE_URL=http://default-env-host:5080\nOO_AUTH_MODE=bearer\nOO_TOKEN=t\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "http://default-env-host:5080" {
		t.Errorf("default .env not resolved: BaseURL = %q", c.BaseURL)
	}
}

func TestLoadEnvOverridesDotenv(t *testing.T) {
	clearOOEnv(t)
	p := writeEnvFile(t, `OO_BASE_URL=http://file-host:5080
OO_AUTH_MODE=basic
OO_USERNAME=admin
OO_PASSWORD=secret
`)
	_ = os.Setenv("OO_BASE_URL", "http://env-host:9000")
	defer os.Unsetenv("OO_BASE_URL")
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.BaseURL != "http://env-host:9000" {
		t.Errorf("env did not override dotenv: %q", c.BaseURL)
	}
}

func TestLoadValidation(t *testing.T) {
	clearOOEnv(t)
	cases := []struct {
		name    string
		content string
		wantErr string
	}{
		{"missing base url", "OO_AUTH_MODE=basic\n", "OO_BASE_URL"},
		{"bad auth mode", "OO_BASE_URL=http://x\nOO_AUTH_MODE=digest\n", "OO_AUTH_MODE"},
		{"basic missing password", "OO_BASE_URL=http://x\nOO_AUTH_MODE=basic\nOO_USERNAME=a\n", "OO_USERNAME"},
		{"bearer missing token", "OO_BASE_URL=http://x\nOO_AUTH_MODE=bearer\n", "OO_TOKEN"},
		{"bad timeout", "OO_BASE_URL=http://x\nOO_AUTH_MODE=bearer\nOO_TOKEN=t\nOO_TIMEOUT_SECONDS=0\n", "OO_TIMEOUT_SECONDS"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeEnvFile(t, tc.content)
			_, err := Load(p)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestParseBool(t *testing.T) {
	for _, v := range []string{"1", "true", "YES", "on"} {
		if b, err := parseBool(v); err != nil || !b {
			t.Errorf("parseBool(%q) = %v, %v", v, b, err)
		}
	}
	for _, v := range []string{"0", "false", "NO", "off"} {
		if b, err := parseBool(v); err != nil || b {
			t.Errorf("parseBool(%q) = %v, %v", v, b, err)
		}
	}
	if _, err := parseBool("maybe"); err == nil {
		t.Error("expected error for 'maybe'")
	}
}
