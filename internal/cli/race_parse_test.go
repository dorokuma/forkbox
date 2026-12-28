package cli

import "testing"

func TestParseRaceCandidateEnvPrefixNotMisparsed(t *testing.T) {
	label, cmd := parseRaceCandidate(0, "CGO_ENABLED=0 go test ./...")
	if label != "cand-1" || cmd != "CGO_ENABLED=0 go test ./..." {
		t.Fatalf("env prefix misparsed: label=%q cmd=%q", label, cmd)
	}

	label, cmd = parseRaceCandidate(1, "fast::CGO_ENABLED=0 go test ./...")
	if label != "fast" || cmd != "CGO_ENABLED=0 go test ./..." {
		t.Fatalf(":: label failed: label=%q cmd=%q", label, cmd)
	}

	label, cmd = parseRaceCandidate(2, "minimal=echo ok > f.txt")
	if label != "minimal" || cmd != "echo ok > f.txt" {
		t.Fatalf("lowercase= label failed: label=%q cmd=%q", label, cmd)
	}
}
