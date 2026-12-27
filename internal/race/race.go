package race

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dorokuma/forkbox/internal/manifest"
	"github.com/dorokuma/forkbox/internal/runtime"
	"github.com/dorokuma/forkbox/internal/sandbox"
	"github.com/dorokuma/forkbox/internal/storage"
)

// Candidate defines one strategy to execute in its own isolated CoW sandbox.
type Candidate struct {
	Label   string `json:"label"`
	Command string `json:"command"`
}

// Options configures a parallel arena run.
type Options struct {
	SourceDir     string
	Candidates    []Candidate
	VerifyCmd     string
	Driver        storage.DriverKind
	Net           sandbox.NetMode
	Tier          string
	MaskSensitive bool
	AllowEnv      []string
	Timeout       time.Duration
	MaxMemMB      uint64
	MaxCPUSec     uint64
	Concurrency   int
	DropLosers    bool
	DropAll       bool
	Shell         string
}

// CandidateResult captures execution, verification, diff, and ranking for one candidate.
type CandidateResult struct {
	Rank          int                  `json:"rank"`
	Label         string               `json:"label"`
	SandboxID     string               `json:"sandbox_id"`
	Dropped       bool                 `json:"dropped"`
	Command       string               `json:"command"`
	ExecOK        bool                 `json:"exec_ok"`
	ExecExitCode  int                  `json:"exec_exit_code"`
	VerifyRan     bool                 `json:"verify_ran"`
	VerifyOK      bool                 `json:"verify_ok"`
	VerifyExit    int                  `json:"verify_exit_code"`
	Passed        bool                 `json:"passed"`
	ChangedFiles  int                  `json:"changed_files"`
	LinesDelta    int                  `json:"lines_delta"`
	TotalDuration time.Duration        `json:"total_duration_ns"`
	ExecResult    *runtime.ExecResult  `json:"exec_result,omitempty"`
	VerifyResult  *runtime.ExecResult  `json:"verify_result,omitempty"`
	Diff          *manifest.DiffReport `json:"diff,omitempty"`
	Error         string               `json:"error,omitempty"`
}

// Report aggregates all ranked candidates and the winning sandbox ID (if any passed).
type Report struct {
	SourceDir   string            `json:"source_dir"`
	VerifyCmd   string            `json:"verify_cmd,omitempty"`
	WinnerID    string            `json:"winner_id,omitempty"`
	WinnerLabel string            `json:"winner_label,omitempty"`
	Results     []CandidateResult `json:"results"`
	Duration    time.Duration     `json:"duration_ns"`
}

// Run executes all candidates concurrently in sibling CoW sandboxes, evaluates the optional
// verification gate, ranks winners deterministically, and optionally cleans up losers.
func Run(ctx context.Context, mgr *sandbox.Manager, opts Options) (*Report, error) {
	if len(opts.Candidates) == 0 {
		return nil, errors.New("race requires at least 1 candidate command")
	}
	if opts.Shell == "" {
		opts.Shell = "/bin/sh"
	}
	conc := opts.Concurrency
	if conc <= 0 || conc > len(opts.Candidates) {
		conc = len(opts.Candidates)
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 5 * time.Minute
	}

	start := time.Now()
	results := make([]CandidateResult, len(opts.Candidates))
	sem := make(chan struct{}, conc)
	var wg sync.WaitGroup

	for i, cand := range opts.Candidates {
		wg.Add(1)
		go func(idx int, c Candidate) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			results[idx] = runOne(ctx, mgr, opts, idx, c)
		}(i, cand)
	}
	wg.Wait()

	// Rank: Passed > VerifyOK > ExecOK > fewer changed lines > faster duration > original label.
	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.Passed != b.Passed {
			return a.Passed
		}
		if a.VerifyOK != b.VerifyOK {
			return a.VerifyOK
		}
		if a.ExecOK != b.ExecOK {
			return a.ExecOK
		}
		if a.LinesDelta != b.LinesDelta {
			return a.LinesDelta < b.LinesDelta
		}
		if a.TotalDuration != b.TotalDuration {
			return a.TotalDuration < b.TotalDuration
		}
		return a.Label < b.Label
	})

	rep := &Report{
		SourceDir: opts.SourceDir,
		VerifyCmd: opts.VerifyCmd,
		Results:   results,
		Duration:  time.Since(start),
	}

	for i := range rep.Results {
		rep.Results[i].Rank = i + 1
	}
	if len(rep.Results) > 0 && rep.Results[0].Passed {
		rep.WinnerID = rep.Results[0].SandboxID
		rep.WinnerLabel = rep.Results[0].Label
	}

	for i := range rep.Results {
		id := rep.Results[i].SandboxID
		if id == "" {
			continue
		}
		shouldDrop := opts.DropAll || (opts.DropLosers && id != rep.WinnerID)
		if shouldDrop {
			if err := mgr.Drop(id); err == nil {
				rep.Results[i].Dropped = true
			}
		}
	}
	return rep, nil
}

func runOne(ctx context.Context, mgr *sandbox.Manager, opts Options, idx int, c Candidate) CandidateResult {
	t0 := time.Now()
	label := strings.TrimSpace(c.Label)
	if label == "" {
		label = fmt.Sprintf("cand-%d", idx+1)
	}
	res := CandidateResult{
		Label:   label,
		Command: c.Command,
	}

	rec, err := mgr.Fork(sandbox.ForkOptions{
		SourceDir:     opts.SourceDir,
		Driver:        opts.Driver,
		Net:           opts.Net,
		MaskSensitive: opts.MaskSensitive,
	})
	if err != nil {
		res.Error = fmt.Sprintf("fork failed: %v", err)
		res.TotalDuration = time.Since(t0)
		return res
	}
	res.SandboxID = rec.ID

	cmdStr := strings.ReplaceAll(c.Command, "{id}", rec.ID)
	cmdStr = strings.ReplaceAll(cmdStr, "{index}", fmt.Sprintf("%d", idx+1))

	execRes, err := mgr.Exec(ctx, rec.ID, sandbox.ExecInput{
		Command:   []string{opts.Shell, "-c", cmdStr},
		Net:       opts.Net,
		Tier:      opts.Tier,
		AllowEnv:  opts.AllowEnv,
		Timeout:   opts.Timeout,
		MaxMemMB:  opts.MaxMemMB,
		MaxCPUSec: opts.MaxCPUSec,
	})
	if err != nil {
		res.Error = fmt.Sprintf("exec failed: %v", err)
		res.TotalDuration = time.Since(t0)
		return res
	}
	res.ExecResult = execRes
	res.ExecExitCode = execRes.ExitCode
	res.ExecOK = execRes.ExitCode == 0 && !execRes.TimedOut

	if res.ExecOK && strings.TrimSpace(opts.VerifyCmd) != "" {
		res.VerifyRan = true
		vRes, err := mgr.Exec(ctx, rec.ID, sandbox.ExecInput{
			Command:   []string{opts.Shell, "-c", opts.VerifyCmd},
			Net:       opts.Net,
			Tier:      opts.Tier,
			AllowEnv:  opts.AllowEnv,
			Timeout:   opts.Timeout,
			MaxMemMB:  opts.MaxMemMB,
			MaxCPUSec: opts.MaxCPUSec,
		})
		if err != nil {
			res.Error = fmt.Sprintf("verify failed: %v", err)
		} else {
			res.VerifyResult = vRes
			res.VerifyExit = vRes.ExitCode
			res.VerifyOK = vRes.ExitCode == 0 && !vRes.TimedOut
		}
	}

	if strings.TrimSpace(opts.VerifyCmd) != "" {
		res.Passed = res.ExecOK && res.VerifyOK
	} else {
		res.Passed = res.ExecOK
	}

	if diffRep, err := mgr.Diff(rec.ID); err == nil {
		res.Diff = diffRep
		res.ChangedFiles = len(diffRep.Changes)
		res.LinesDelta = diffRep.TotalAdded + diffRep.TotalRemoved
	}
	res.TotalDuration = time.Since(t0)
	return res
}
