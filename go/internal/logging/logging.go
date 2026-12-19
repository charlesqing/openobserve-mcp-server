// Package logging configures the process-wide structured logger (log/slog).
//
// Environment variables (process environment first, then the .env file):
//
//	OO_LOG_FORMAT  text | json           (default text)
//	OO_LOG_LEVEL   debug|info|warn|error (default info)
//
// All output goes to stderr: in stdio mode stdout is a pure JSON-RPC channel
// and must never carry diagnostics.
package logging

import (
	"log/slog"
	"os"
	"strings"

	"github.com/charlesqing/openobserve-mcp-server/internal/config"
)

// Init builds the default slog logger from the environment and installs it
// via slog.SetDefault. It never fails: unknown values fall back to defaults.
func Init() *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(config.LookupEnv("OO_LOG_LEVEL")) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	var h slog.Handler
	if strings.EqualFold(config.LookupEnv("OO_LOG_FORMAT"), "json") {
		h = slog.NewJSONHandler(os.Stderr, opts)
	} else {
		h = slog.NewTextHandler(os.Stderr, opts)
	}
	logger := slog.New(h)
	slog.SetDefault(logger)
	return logger
}
