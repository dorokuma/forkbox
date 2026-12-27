package race

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dorokuma/forkbox/internal/sandbox"
	"github.com/dorokuma/forkbox/internal/storage"
)

func TestParallelRaceRanksCleanWinnerAndDropsLosers(t *testing.T) {
	tmp := t.TempDir()
	hostDir := filepath.Join(tmp, "repo")
	stateDir := filepath.Join(tmp, "state")
	if err := os.MkdirAll(hostDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hostDir, "answer.txt"), []byte("0\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, err := sandbox.NewManager(stateDir)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := Run(context.Background(), mgr, Options{
		SourceDir: hostDir,
		Candidates: []Candidate{
			{Label: "broken", Command: "echo wrong > answer.txt"},
			{Label: "bloated", Command: "printf '42\\nextra1\\nextra2\\nextra3\\n' > answer.txt && touch extra.txt"},
			{Label: "clean", Command: "echo 42 > answer.txt"},
		},
		VerifyCmd:     `head -n 1 answer.txt | grep -qx "42"`,
		Driver:        storage.DriverAuto,
		Net:           sandbox.NetLoopback,
		MaskSensitive: true,
		Timeout:       15 * time.Second,
		DropLosers:    true,
	})
	if err != nil {
		t.Fatalf("race.Run: %v", err)
	}
	if rep.WinnerLabel != "clean" {
		t.Fatalf("expected winner 'clean', got %q (results=%+v)", rep.WinnerLabel, rep.Results)
	}
	if rep.WinnerID == "" {
		t.Fatal("expected non-empty WinnerID")
	}

	// Verify losers were dropped and only winner remains.
	remaining, err := mgr.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].ID != rep.WinnerID {
		t.Fatalf("expected only winner %s remaining, got %d", rep.WinnerID, len(remaining))
	}

	// Verify host file is still untouched until explicit apply.
	hostRaw, _ := os.ReadFile(filepath.Join(hostDir, "answer.txt"))
	if string(hostRaw) != "0\n" {
		t.Fatalf("host mutated during race: %q", string(hostRaw))
	}
	_ = mgr.Drop(rep.WinnerID)
}
