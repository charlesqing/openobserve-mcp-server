// Package config loads OpenObserve connection settings from env and dotenv files.
package config

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config mirrors the Python OpenObserveConfig (stdio server, read-only API).
type Config struct {
	BaseURL        string
	OrgID          string
	AuthMode       string // "basic" or "bearer"
	Username       string
	Password       string
	Token          string
	TimeoutSeconds float64
	VerifySSL      bool
}

const appDirName = "openobserve-mcp"

// legacyConfigFilename is the per-user config name kept for backwards
// compatibility with installs created before the .env.example workflow.
const legacyConfigFilename = "config.env"

// Load resolves config with precedence: env overrides dotenv file.
// dotenvPath may be empty; when empty the working-directory `.env` (the
// copy of .env.example) is probed first, then `.env.local`, then the
// legacy per-user XDG path.
func Load(dotenvPath string) (*Config, error) {
	env := envMap()
	merged := map[string]string{}

	resolved := resolveDotenvPath(dotenvPath, env)
	if resolved != "" {
		vals, err := loadDotenv(resolved)
		if err != nil {
			return nil, err
		}
		for k, v := range vals {
			merged[k] = v
		}
	}
	for k, v := range env {
		merged[k] = v
	}

	baseURL := strings.TrimRight(strings.TrimSpace(merged["OO_BASE_URL"]), "/")
	if baseURL == "" {
		return nil, fmt.Errorf("missing required configuration value: OO_BASE_URL")
	}
	authMode := strings.ToLower(strings.TrimSpace(merged["OO_AUTH_MODE"]))
	if authMode != "basic" && authMode != "bearer" {
		return nil, fmt.Errorf("OO_AUTH_MODE must be either 'basic' or 'bearer'")
	}
	timeout := 20.0
	if raw := strings.TrimSpace(merged["OO_TIMEOUT_SECONDS"]); raw != "" {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("OO_TIMEOUT_SECONDS must be greater than zero")
		}
		timeout = v
	}
	verifySSL := true
	if raw := strings.TrimSpace(merged["OO_VERIFY_SSL"]); raw != "" {
		v, err := parseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("OO_VERIFY_SSL must be a boolean-like value")
		}
		verifySSL = v
	}

	c := &Config{
		BaseURL:        baseURL,
		OrgID:          strings.TrimSpace(merged["OO_ORG_ID"]),
		AuthMode:       authMode,
		Username:       strings.TrimSpace(merged["OO_USERNAME"]),
		Password:       strings.TrimSpace(merged["OO_PASSWORD"]),
		Token:          strings.TrimSpace(merged["OO_TOKEN"]),
		TimeoutSeconds: timeout,
		VerifySSL:      verifySSL,
	}

	if authMode == "basic" && (c.Username == "" || c.Password == "") {
		return nil, fmt.Errorf("basic auth requires OO_USERNAME and OO_PASSWORD")
	}
	if authMode == "bearer" && c.Token == "" {
		return nil, fmt.Errorf("bearer auth requires OO_TOKEN")
	}
	return c, nil
}

func envMap() map[string]string {
	out := map[string]string{}
	for _, kv := range os.Environ() {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 {
			out[parts[0]] = parts[1]
		}
	}
	return out
}

// LookupEnv returns the effective value for key using the same precedence
// as Load: process environment first, then the resolved dotenv file
// (.env in the working directory, OO_CONFIG_FILE, or the legacy XDG path).
// Intended for settings read before Load (logging, audit) so they honor
// .env as well. Never fails: errors degrade to "".
func LookupEnv(key string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	resolved := resolveDotenvPath("", envMap())
	if resolved == "" {
		return ""
	}
	vals, err := loadDotenv(resolved)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(vals[key])
}

func resolveDotenvPath(explicit string, env map[string]string) string {
	if explicit != "" {
		if _, err := os.Stat(explicit); err == nil {
			return explicit
		}
		return ""
	}
	if p := strings.TrimSpace(env["OO_CONFIG_FILE"]); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
		return ""
	}
	// dotenv convention: `.env` in the working directory (copied from
	// .env.example), with `.env.local` as a machine-local override.
	if _, err := os.Stat(".env"); err == nil {
		return ".env"
	}
	if _, err := os.Stat(".env.local"); err == nil {
		return ".env.local"
	}
	// Legacy per-user path kept as a fallback for existing installs.
	userPath := defaultConfigPath(env)
	if _, err := os.Stat(userPath); err == nil {
		return userPath
	}
	return ""
}

// DefaultConfigPath returns the per-user config path, matching XDG semantics.
func DefaultConfigPath() string { return defaultConfigPath(envMap()) }

func defaultConfigPath(env map[string]string) string {
	base := ""
	if xdg := strings.TrimSpace(env["XDG_CONFIG_HOME"]); xdg != "" {
		base = expandUser(xdg)
	} else {
		home := strings.TrimSpace(env["HOME"])
		if home == "" {
			if h, err := os.UserHomeDir(); err == nil {
				home = h
			}
		}
		base = filepath.Join(expandUser(home), ".config")
	}
	return filepath.Join(base, appDirName, legacyConfigFilename)
}

func expandUser(p string) string {
	if p == "~" {
		if h, err := os.UserHomeDir(); err == nil {
			return h
		}
	}
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[2:])
		}
	}
	return p
}

func loadDotenv(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	values := map[string]string{}
	scanner := bufio.NewScanner(f)
	line := 0
	for scanner.Scan() {
		line++
		s := strings.TrimSpace(scanner.Text())
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		if strings.HasPrefix(s, "export ") {
			s = strings.TrimSpace(strings.TrimPrefix(s, "export "))
		}
		parts := strings.SplitN(s, "=", 2)
		if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
			return nil, fmt.Errorf("invalid dotenv line %d in %s", line, path)
		}
		key := strings.TrimSpace(parts[0])
		values[key] = stripQuotes(strings.TrimSpace(parts[1]))
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}

func stripQuotes(s string) string {
	if len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '\'' || first == '"') && first == last {
			return s[1 : len(s)-1]
		}
	}
	return s
}

func parseBool(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true, nil
	case "0", "false", "no", "off":
		return false, nil
	default:
		return false, fmt.Errorf("not a boolean")
	}
}
