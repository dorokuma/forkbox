package config

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// RepoConfig represents optional declarative settings loaded from <repo>/.forkbox.toml.
type RepoConfig struct {
	Driver        string
	Net           string
	Tier          string
	TTL           time.Duration
	Timeout       time.Duration
	MaskSensitive *bool
	AllowEnv      []string
	MaxMemMB      uint64
	MaxCPUSec     uint64
	VerifyCmd     string
}

// Load reads <sourceDir>/.forkbox.toml if present. Missing file returns empty RepoConfig, nil.
func Load(sourceDir string) (RepoConfig, error) {
	var cfg RepoConfig
	p := filepath.Join(sourceDir, ".forkbox.toml")
	f, err := os.Open(p)
	if err != nil {
		if os.IsNotExist(err) {
			return cfg, nil
		}
		return cfg, err
	}
	defer f.Close()

	section := ""
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.Index(line, " #"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:eq]))
		val := strings.TrimSpace(line[eq+1:])
		switch section {
		case "", "sandbox":
			switch key {
			case "driver":
				cfg.Driver = unquote(val)
			case "net":
				cfg.Net = unquote(val)
			case "tier":
				cfg.Tier = unquote(val)
			case "ttl":
				if d, err := time.ParseDuration(unquote(val)); err == nil && d > 0 {
					cfg.TTL = d
				}
			case "timeout":
				if d, err := time.ParseDuration(unquote(val)); err == nil && d > 0 {
					cfg.Timeout = d
				}
			case "mask_secrets", "mask_sensitive":
				if b, err := strconv.ParseBool(unquote(val)); err == nil {
					cfg.MaskSensitive = &b
				}
			case "allow_env":
				cfg.AllowEnv = parseStringArray(val)
			case "max_mem_mb":
				if n, err := strconv.ParseUint(unquote(val), 10, 64); err == nil {
					cfg.MaxMemMB = n
				}
			case "max_cpu_sec":
				if n, err := strconv.ParseUint(unquote(val), 10, 64); err == nil {
					cfg.MaxCPUSec = n
				}
			}
		case "race":
			if key == "verify" {
				cfg.VerifyCmd = unquote(val)
			}
		}
	}
	return cfg, sc.Err()
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && ((s[0] == '"' && s[len(s)-1] == '"') || (s[0] == '\'' && s[len(s)-1] == '\'')) {
		return s[1 : len(s)-1]
	}
	return s
}

func parseStringArray(s string) []string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		s = s[1 : len(s)-1]
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		v := unquote(part)
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
