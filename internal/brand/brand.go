package brand

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	DisplayName, CLISlug, ConfigDir, EnvPrefix, OpenRepoURL, TrademarkStatus string
	EnvLegacyPrefixes                                                        []string
}

const (
	AppName      = "Tongtou Matrix"
	BinaryName   = "tongtou"
	EnvPrefix    = "TONGTOU_"
	StateDirName = ".tongtou"
)

func DefaultConfig() Config {
	return Config{
		DisplayName:     AppName,
		CLISlug:         BinaryName,
		ConfigDir:       StateDirName,
		EnvPrefix:       EnvPrefix,
		OpenRepoURL:     "https://github.com/tongtou-matrix/tongtou-matrix",
		TrademarkStatus: "Tongtou Matrix Contributors",
	}
}

// Load accepts only the seven known keys in the shipped, intentionally small TOML subset.
func Load(path string) (Config, error) {
	var c Config
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	seen := map[string]bool{}
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		line := strings.TrimSpace(scan.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kv := strings.SplitN(line, "=", 2)
		if len(kv) != 2 {
			return c, fmt.Errorf("invalid brand line")
		}
		k, v := strings.TrimSpace(kv[0]), strings.TrimSpace(kv[1])
		if seen[k] {
			return c, fmt.Errorf("duplicate brand key")
		}
		seen[k] = true
		switch k {
		case "display_name":
			c.DisplayName, err = strconv.Unquote(v)
		case "cli_slug":
			c.CLISlug, err = strconv.Unquote(v)
		case "config_dir":
			c.ConfigDir, err = strconv.Unquote(v)
		case "env_prefix":
			c.EnvPrefix, err = strconv.Unquote(v)
		case "open_repo_url":
			c.OpenRepoURL, err = strconv.Unquote(v)
		case "trademark_status":
			c.TrademarkStatus, err = strconv.Unquote(v)
		case "env_legacy_prefixes":
			if !strings.HasPrefix(v, "[") || !strings.HasSuffix(v, "]") {
				return c, fmt.Errorf("invalid legacy prefix list")
			}
			inner := strings.TrimSpace(v[1 : len(v)-1])
			if inner != "" {
				for _, item := range strings.Split(inner, ",") {
					s, e := strconv.Unquote(strings.TrimSpace(item))
					if e != nil {
						return c, e
					}
					c.EnvLegacyPrefixes = append(c.EnvLegacyPrefixes, s)
				}
			}
		default:
			return c, fmt.Errorf("unknown brand key %q", k)
		}
		if err != nil {
			return c, err
		}
	}
	if err := scan.Err(); err != nil {
		return c, err
	}
	if len(seen) != 7 || c.CLISlug == "" || c.ConfigDir == "" || c.EnvPrefix == "" {
		return c, fmt.Errorf("incomplete brand config")
	}
	return c, nil
}

func ResolveEnv(c Config, key string, lookup func(string) (string, bool)) (string, bool) {
	if v, ok := lookup(c.EnvPrefix + key); ok {
		return v, true
	}
	for _, prefix := range c.EnvLegacyPrefixes {
		if v, ok := lookup(prefix + key); ok {
			return v, true
		}
	}
	return "", false
}

func ResolveConfigDir(c Config, home string) (string, error) {
	if c.ConfigDir == "" || filepath.IsAbs(c.ConfigDir) || filepath.Base(c.ConfigDir) != c.ConfigDir || c.ConfigDir == "." || c.ConfigDir == ".." {
		return "", fmt.Errorf("unsafe config dir")
	}
	return filepath.Join(home, c.ConfigDir), nil
}
