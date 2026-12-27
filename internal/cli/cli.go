package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/dorokuma/forkbox/internal/manifest"
	"github.com/dorokuma/forkbox/internal/sandbox"
	"github.com/dorokuma/forkbox/internal/storage"
)

const Version = "0.1.0"

// Run executes the forkbox CLI and returns the process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	stateDir, subcmd, rest, code := parseGlobal(args, stdout, stderr)
	if code >= 0 {
		return code
	}

	switch subcmd {
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "forkbox %s\n", Version)
		return 0
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	}

	mgr, err := sandbox.NewManager(stateDir)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	switch subcmd {
	case "doctor":
		return cmdDoctor(mgr, rest, stdout, stderr)
	case "fork":
		return cmdFork(mgr, rest, stdout, stderr)
	case "exec":
		return cmdExec(ctx, mgr, rest, stdout, stderr)
	case "list", "ls":
		return cmdList(mgr, rest, stdout, stderr)
	case "diff":
		return cmdDiff(mgr, rest, stdout, stderr)
	case "apply":
		return cmdApply(mgr, rest, stdout, stderr)
	case "drop", "rm":
		return cmdDrop(mgr, rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", subcmd)
		printUsage(stderr)
		return 2
	}
}

func parseGlobal(args []string, stdout, stderr io.Writer) (stateDir, subcmd string, rest []string, exitCode int) {
	exitCode = -1
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" {
			i++
			break
		}
		if a == "-h" || a == "--help" {
			printUsage(stdout)
			return "", "", nil, 0
		}
		if a == "--version" || a == "-v" {
			fmt.Fprintf(stdout, "forkbox %s\n", Version)
			return "", "", nil, 0
		}
		if a == "--state-dir" || a == "-state-dir" {
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "error: --state-dir requires a value")
				return "", "", nil, 2
			}
			stateDir = args[i+1]
			i += 2
			continue
		}
		if strings.HasPrefix(a, "--state-dir=") {
			stateDir = strings.TrimPrefix(a, "--state-dir=")
			i++
			continue
		}
		if strings.HasPrefix(a, "-state-dir=") {
			stateDir = strings.TrimPrefix(a, "-state-dir=")
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			fmt.Fprintf(stderr, "error: unknown global flag %q\n", a)
			return "", "", nil, 2
		}
		break
	}
	if i >= len(args) {
		printUsage(stderr)
		return "", "", nil, 2
	}
	return stateDir, args[i], args[i+1:], -1
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `forkbox %s — Millisecond CoW ephemeral workspace sandboxes for coding agents

Usage:
  forkbox [--state-dir <dir>] <command> [flags]

Commands:
  doctor   Probe host CoW (FICLONE/reflink), bwrap/userns, and Landlock capabilities
  fork     Create an instant CoW workspace fork with Base Manifest & secret masking
  exec     Run a command inside an isolated sandbox (forkbox exec <id> -- <cmd...>)
  list     List active and expired sandboxes
  diff     Show clean ignore-aware unified diff against Base Manifest
  apply    3-way drift-checked atomic apply back to host workspace (exit 3 on conflict)
  drop     Remove a sandbox (<id>, --expired, or --all)
  version  Print version
`, Version)
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func cmdDoctor(mgr *sandbox.Manager, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("doctor")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "error: doctor: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: doctor: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	caps := mgr.Doctor()
	if *jsonOut {
		return writeJSON(stdout, stderr, caps)
	}
	fmt.Fprintf(stdout, "Forkbox Doctor (%s/%s)\n", caps.OS, caps.Arch)
	fmt.Fprintf(stdout, "  State Dir:          %s (%s)\n", caps.StateDir, caps.FSName)
	fmt.Fprintf(stdout, "  Reflink (FICLONE):  %v\n", caps.ReflinkSupported)
	fmt.Fprintf(stdout, "  Bubblewrap (bwrap): usable=%v path=%s\n", caps.BwrapUsable, caps.BwrapPath)
	fmt.Fprintf(stdout, "  Landlock ABI:       v%d\n", caps.LandlockABI)
	fmt.Fprintf(stdout, "  Recommended Driver: %s\n", caps.RecommendedDriver)
	fmt.Fprintf(stdout, "  Containment Tier:   %s\n", caps.RecommendedTier)
	for _, note := range caps.Notes {
		fmt.Fprintf(stdout, "  Note:               %s\n", note)
	}
	return 0
}

func cmdFork(mgr *sandbox.Manager, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("fork")
	cwdFlag := fs.String("cwd", "", "source directory to fork (default: current directory)")
	name := fs.String("name", "", "optional unique sandbox alias")
	driver := fs.String("driver", "auto", "storage driver: auto|reflink|snapshot")
	netMode := fs.String("net", "loopback", "network policy: loopback|none|host")
	ttl := fs.Duration("ttl", 2*time.Hour, "time-to-live duration")
	noMask := fs.Bool("no-mask-secrets", false, "do not mask .env/key files")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "error: fork: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: fork: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}

	src := *cwdFlag
	if strings.TrimSpace(src) == "" {
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintf(stderr, "error: fork: %v\n", err)
			return 1
		}
		src = wd
	}

	rec, err := mgr.Fork(sandbox.ForkOptions{
		SourceDir:     src,
		Name:          *name,
		Driver:        storage.DriverKind(*driver),
		Net:           sandbox.NetMode(*netMode),
		MaskSensitive: !*noMask,
		TTL:           *ttl,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: fork: %v\n", err)
		return 1
	}

	if *jsonOut {
		return writeJSON(stdout, stderr, rec)
	}
	fmt.Fprintf(stdout, "Forked %s (driver=%s, files=%d, reflinked=%d, masked=%d, %.1fms)\n",
		rec.ID, rec.DriverUsed, rec.FilesCloned, rec.ReflinkedFiles, len(rec.MaskedFiles),
		float64(rec.CloneDurationNS)/1e6)
	fmt.Fprintf(stdout, "  Source:  %s\n", rec.SourceDir)
	fmt.Fprintf(stdout, "  WorkDir: %s\n", rec.WorkDir)
	return 0
}

func cmdExec(ctx context.Context, mgr *sandbox.Manager, args []string, stdout, stderr io.Writer) int {
	// Split around "--" so command flags are never consumed by forkbox's flag parser.
	var fbArgs, cmdArgs []string
	sepIdx := -1
	for i, a := range args {
		if a == "--" {
			sepIdx = i
			break
		}
	}
	if sepIdx >= 0 {
		fbArgs = args[:sepIdx]
		cmdArgs = args[sepIdx+1:]
	} else {
		fbArgs = args
	}

	if len(fbArgs) == 0 {
		fmt.Fprintln(stderr, "error: exec: usage: forkbox exec <id|name> [flags] -- <command...>")
		return 2
	}

	// Support flags either before or after <id|name>.
	var id string
	var flagArgs []string
	i := 0
	for i < len(fbArgs) {
		a := fbArgs[i]
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
			if !strings.Contains(a, "=") && a != "--json" && a != "-json" && a != "--force-guarded" && i+1 < len(fbArgs) {
				i++
				flagArgs = append(flagArgs, fbArgs[i])
			}
			i++
			continue
		}
		if id == "" {
			id = a
			i++
			continue
		}
		// Remaining tokens without "--" are treated as the command.
		cmdArgs = append(fbArgs[i:], cmdArgs...)
		break
	}

	fs := newFlagSet("exec")
	netMode := fs.String("net", "", "override network policy: loopback|none|host")
	timeout := fs.Duration("timeout", 5*time.Minute, "command timeout")
	allowEnv := fs.String("allow-env", "", "comma-separated host env keys allowed into sandbox")
	forceGuarded := fs.Bool("force-guarded", false, "force guarded subprocess tier")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := fs.Parse(flagArgs); err != nil {
		fmt.Fprintf(stderr, "error: exec: %v\n", err)
		return 2
	}
	if id == "" || len(cmdArgs) == 0 {
		fmt.Fprintln(stderr, "error: exec: usage: forkbox exec <id|name> [flags] -- <command...>")
		return 2
	}

	var allowList []string
	if strings.TrimSpace(*allowEnv) != "" {
		for _, k := range strings.Split(*allowEnv, ",") {
			if k = strings.TrimSpace(k); k != "" {
				allowList = append(allowList, k)
			}
		}
	}

	res, err := mgr.Exec(ctx, id, sandbox.ExecInput{
		Command:      cmdArgs,
		Net:          sandbox.NetMode(*netMode),
		AllowEnv:     allowList,
		Timeout:      *timeout,
		ForceGuarded: *forceGuarded,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: exec: %v\n", err)
		return 1
	}

	if *jsonOut {
		if code := writeJSON(stdout, stderr, res); code != 0 {
			return code
		}
		return res.ExitCode
	}
	if res.Stdout != "" {
		_, _ = io.WriteString(stdout, res.Stdout)
	}
	if res.Stderr != "" {
		_, _ = io.WriteString(stderr, res.Stderr)
	}
	return res.ExitCode
}

func cmdList(mgr *sandbox.Manager, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("list")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(stderr, "error: list: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: list: unexpected positional arguments: %v\n", fs.Args())
		return 2
	}
	recs, err := mgr.List()
	if err != nil {
		fmt.Fprintf(stderr, "error: list: %v\n", err)
		return 1
	}
	if *jsonOut {
		return writeJSON(stdout, stderr, recs)
	}
	if len(recs) == 0 {
		fmt.Fprintln(stdout, "No sandboxes.")
		return 0
	}
	for _, r := range recs {
		status := "active"
		if r.Expired {
			status = "expired"
		}
		alias := ""
		if r.Name != "" {
			alias = " (" + r.Name + ")"
		}
		fmt.Fprintf(stdout, "%s%s  %-7s  driver=%-8s  src=%s\n", r.ID, alias, status, r.DriverUsed, r.SourceDir)
	}
	return 0
}

func cmdDiff(mgr *sandbox.Manager, args []string, stdout, stderr io.Writer) int {
	id, flagArgs, err := extractOnePositional(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: diff: %v\n", err)
		return 2
	}
	fs := newFlagSet("diff")
	statOnly := fs.Bool("stat", false, "show summary stat only")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		fmt.Fprintf(stderr, "error: diff: %v\n", err)
		return 2
	}
	rep, err := mgr.Diff(id)
	if err != nil {
		fmt.Fprintf(stderr, "error: diff: %v\n", err)
		return 1
	}
	if *jsonOut {
		return writeJSON(stdout, stderr, rep)
	}
	if len(rep.Changes) == 0 {
		fmt.Fprintln(stdout, "No changes.")
		return 0
	}
	if *statOnly {
		for _, c := range rep.Changes {
			fmt.Fprintf(stdout, "  %-8s  %s (+%d -%d)\n", c.Kind, c.Path, c.Added, c.Removed)
		}
		fmt.Fprintf(stdout, "%d file(s) changed, +%d -%d\n", len(rep.Changes), rep.TotalAdded, rep.TotalRemoved)
		return 0
	}
	for _, c := range rep.Changes {
		_, _ = io.WriteString(stdout, c.Patch)
	}
	return 0
}

func cmdApply(mgr *sandbox.Manager, args []string, stdout, stderr io.Writer) int {
	id, flagArgs, err := extractOnePositional(args)
	if err != nil {
		fmt.Fprintf(stderr, "error: apply: %v\n", err)
		return 2
	}
	fs := newFlagSet("apply")
	dryRun := fs.Bool("dry-run", false, "check conflicts without modifying host")
	force := fs.Bool("force", false, "override 3-way host drift conflicts")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		fmt.Fprintf(stderr, "error: apply: %v\n", err)
		return 2
	}
	res, err := mgr.Apply(id, manifest.ApplyOptions{
		DryRun: *dryRun,
		Force:  *force,
	})
	var conflictErr *manifest.ConflictError
	if errors.As(err, &conflictErr) {
		if *jsonOut {
			_ = writeJSON(stdout, stderr, res)
		} else {
			fmt.Fprintf(stderr, "error: apply: %v\n", conflictErr)
		}
		return 3
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: apply: %v\n", err)
		return 1
	}
	if *jsonOut {
		return writeJSON(stdout, stderr, res)
	}
	verb := "Applied"
	if res.DryRun {
		verb = "Dry-run verified"
	}
	fmt.Fprintf(stdout, "%s %d file change(s).\n", verb, len(res.Applied))
	for _, c := range res.Applied {
		fmt.Fprintf(stdout, "  %-8s  %s\n", c.Kind, c.Path)
	}
	return 0
}

func cmdDrop(mgr *sandbox.Manager, args []string, stdout, stderr io.Writer) int {
	var pos []string
	var flagArgs []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flagArgs = append(flagArgs, a)
		} else {
			pos = append(pos, a)
		}
	}
	fs := newFlagSet("drop")
	expired := fs.Bool("expired", false, "drop all expired sandboxes")
	all := fs.Bool("all", false, "drop all sandboxes")
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(flagArgs); err != nil {
		fmt.Fprintf(stderr, "error: drop: %v\n", err)
		return 2
	}

	var dropped []string
	var err error
	switch {
	case *all:
		if len(pos) > 0 {
			fmt.Fprintln(stderr, "error: drop: cannot combine --all with a sandbox id")
			return 2
		}
		dropped, err = mgr.DropAll()
	case *expired:
		if len(pos) > 0 {
			fmt.Fprintln(stderr, "error: drop: cannot combine --expired with a sandbox id")
			return 2
		}
		dropped, err = mgr.DropExpired()
	case len(pos) == 1:
		err = mgr.Drop(pos[0])
		if err == nil {
			dropped = []string{pos[0]}
		}
	default:
		fmt.Fprintln(stderr, "error: drop: specify <id|name>, --expired, or --all")
		return 2
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: drop: %v\n", err)
		return 1
	}
	if *jsonOut {
		return writeJSON(stdout, stderr, map[string]any{"dropped": dropped})
	}
	fmt.Fprintf(stdout, "Dropped %d sandbox(es).\n", len(dropped))
	return 0
}

func extractOnePositional(args []string) (string, []string, error) {
	var pos []string
	var flags []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
		} else {
			pos = append(pos, a)
		}
	}
	if len(pos) != 1 {
		return "", nil, fmt.Errorf("expected exactly 1 sandbox id/name, got %d", len(pos))
	}
	return pos[0], flags, nil
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "error: encode json: %v\n", err)
		return 1
	}
	return 0
}
