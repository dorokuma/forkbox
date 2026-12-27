package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadRepoConfig(t *testing.T) {
	dir := t.TempDir()
	toml := `
[sandbox]
driver = "reflink"
net = "none"
ttl = "45m"
mask_secrets = false
allow_env = ["CI", "GOFLAGS"]
max_mem_mb = 512

[race]
verify = "go test ./..."
`
	if err := os.WriteFile(filepath.Join(dir, ".forkbox.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Driver != "reflink" || cfg.Net != "none" || cfg.TTL != 45*time.Minute {
		t.Fatalf("unexpected sandbox config: %+v", cfg)
	}
	if cfg.MaskSensitive == nil || *cfg.MaskSensitive != false {
		t.Fatalf("expected mask_secrets=false, got %v", cfg.MaskSensitive)
	}
	if len(cfg.AllowEnv) != 2 || cfg.AllowEnv[0] != "CI" || cfg.MaxMemMB != 512 || cfg.VerifyCmd != "go test ./..." {
		t.Fatalf("unexpected extended config: %+v", cfg)
	}
}
