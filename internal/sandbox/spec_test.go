package sandbox

import (
	"testing"
	"time"
)

func TestSpecValidate(t *testing.T) {
	ok := Spec{
		ID:            "sb-001",
		SourceDir:     "/tmp/demo-repo",
		Net:           NetLoopback,
		MaskSensitive: true,
		TTL:           30 * time.Minute,
	}
	if err := ok.Validate(); err != nil {
		t.Fatalf("expected valid spec, got error: %v", err)
	}

	rootSpec := ok
	rootSpec.SourceDir = "/"
	if err := rootSpec.Validate(); err == nil {
		t.Fatal("expected root filesystem / to be rejected")
	}

	relSpec := ok
	relSpec.SourceDir = "relative/path"
	if err := relSpec.Validate(); err == nil {
		t.Fatal("expected relative source_dir to be rejected")
	}

	badNet := ok
	badNet.Net = NetMode("bridge-wild")
	if err := badNet.Validate(); err == nil {
		t.Fatal("expected invalid NetMode to be rejected")
	}
}
