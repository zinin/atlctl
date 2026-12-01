package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/zinin/atlctl/internal/output"
)

// ResolveConfigPath resolves the config file path using precedence:
// --config flag > ATLCTL_CONFIG env > OS default (§7.1).
func ResolveConfigPath(flagValue string, lookupEnv func(string) (string, bool)) (string, error) {
	if strings.TrimSpace(flagValue) != "" {
		return ExpandHome(strings.TrimSpace(flagValue))
	}
	if lookupEnv != nil {
		if v, ok := lookupEnv("ATLCTL_CONFIG"); ok && strings.TrimSpace(v) != "" {
			return ExpandHome(strings.TrimSpace(v))
		}
	}
	return DefaultConfigPath(lookupEnv)
}

// DefaultConfigPath returns the OS-specific default config.yaml path (§7.1).
func DefaultConfigPath(lookupEnv func(string) (string, bool)) (string, error) {
	if runtime.GOOS == "windows" {
		if appData := envOrOS(lookupEnv, "APPDATA"); appData != "" {
			return filepath.Join(appData, "atlctl", "config.yaml"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Roaming", "atlctl", "config.yaml"), nil
	}
	if xdg := envOrOS(lookupEnv, "XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "atlctl", "config.yaml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "atlctl", "config.yaml"), nil
}

// DefaultCachePath returns the OS-specific projects.json cache path (§7.5).
func DefaultCachePath(lookupEnv func(string) (string, bool)) (string, error) {
	if runtime.GOOS == "windows" {
		if local := envOrOS(lookupEnv, "LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "atlctl", "cache", "projects.json"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Local", "atlctl", "cache", "projects.json"), nil
	}
	if xdg := envOrOS(lookupEnv, "XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "atlctl", "projects.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".cache", "atlctl", "projects.json"), nil
}

// DefaultJournalPath returns the OS-specific journal.jsonl path (§10.5).
func DefaultJournalPath(lookupEnv func(string) (string, bool)) (string, error) {
	if runtime.GOOS == "windows" {
		if local := envOrOS(lookupEnv, "LOCALAPPDATA"); local != "" {
			return filepath.Join(local, "atlctl", "journal.jsonl"), nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Local", "atlctl", "journal.jsonl"), nil
	}
	if xdg := envOrOS(lookupEnv, "XDG_STATE_HOME"); xdg != "" {
		return filepath.Join(xdg, "atlctl", "journal.jsonl"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "atlctl", "journal.jsonl"), nil
}

// ExpandHome replaces a leading "~" or "~/" with the user's home directory.
func ExpandHome(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

// CheckFilePermissions rejects group/world-accessible config files on Unix (§7.1).
func CheckFilePermissions(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return output.NewError(
			output.ExitConfig,
			"config_permissions",
			fmt.Sprintf("config file %s has overly permissive mode %04o", path, fi.Mode().Perm()),
			fmt.Sprintf("run: chmod 600 %s", path),
		)
	}
	return nil
}

func envOrOS(lookupEnv func(string) (string, bool), key string) string {
	if lookupEnv != nil {
		v, ok := lookupEnv(key)
		if ok {
			return strings.TrimSpace(v)
		}
		return ""
	}
	return strings.TrimSpace(os.Getenv(key))
}
