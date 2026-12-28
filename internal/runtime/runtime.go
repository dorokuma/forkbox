package runtime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dorokuma/forkbox/internal/probe"
)

// ExecOptions configures a sandboxed command execution.
type ExecOptions struct {
	SourceDir     string
	WorkDir       string
	TmpDir        string
	NetMode       string // "loopback", "none", "host"
	Tier          string // "auto", "namespace", "landlock", "guarded"
	MaskSensitive bool
	AllowEnv      []string
	Timeout       time.Duration
	MaxMemMB      uint64
	MaxCPUSec     uint64
	Command       []string
	Stdin         io.Reader
	// StreamStdout / StreamStderr optionally mirror output live in addition to capturing it.
	StreamStdout io.Writer
	StreamStderr io.Writer
	// ForceGuarded disables bwrap and landlock even when available.
	ForceGuarded bool
	// SelfBinary overrides os.Executable() when spawning the Landlock trampoline.
	SelfBinary string
}

// ExecResult captures command outcome and active containment metadata.
type ExecResult struct {
	ExitCode int                   `json:"exit_code"`
	Stdout   string                `json:"stdout"`
	Stderr   string                `json:"stderr"`
	TierUsed probe.ContainmentTier `json:"tier_used"`
	NetMode  string                `json:"net_mode"`
	Duration time.Duration         `json:"duration_ns"`
	TimedOut bool                  `json:"timed_out"`
}

// Run executes opts.Command inside the strongest available containment tier,
// scrubbing sensitive host environment variables and reaping the full process group on exit.
func Run(ctx context.Context, caps probe.Capabilities, opts ExecOptions) (*ExecResult, error) {
	if len(opts.Command) == 0 {
		return nil, errors.New("command must not be empty")
	}
	if opts.WorkDir == "" || !filepath.IsAbs(opts.WorkDir) {
		return nil, fmt.Errorf("invalid workdir: %q", opts.WorkDir)
	}
	if opts.TmpDir == "" || !filepath.IsAbs(opts.TmpDir) {
		return nil, fmt.Errorf("invalid tmpdir: %q", opts.TmpDir)
	}
	if err := os.MkdirAll(opts.TmpDir, 0o700); err != nil {
		return nil, fmt.Errorf("ensure tmpdir: %w", err)
	}

	netMode := opts.NetMode
	if netMode == "" {
		netMode = "loopback"
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	tier, err := resolveTier(caps, opts)
	if err != nil {
		return nil, err
	}

	var cmd *exec.Cmd
	switch tier {
	case probe.TierNamespace:
		args := buildBwrapArgs(opts.SourceDir, opts.WorkDir, opts.TmpDir, netMode, opts.MaskSensitive, opts.Command)
		cmd = exec.Command(caps.BwrapPath, args...)

	case probe.TierLandlock:
		selfBin := opts.SelfBinary
		if selfBin == "" {
			selfBin, err = os.Executable()
			if err != nil {
				return nil, fmt.Errorf("resolve executable for landlock: %w", err)
			}
		}
		trampArgs := []string{
			"__landlock-exec",
			"--work-dir", opts.WorkDir,
			"--tmp-dir", opts.TmpDir,
			"--max-mem-mb", strconv.FormatUint(opts.MaxMemMB, 10),
			"--max-cpu-sec", strconv.FormatUint(opts.MaxCPUSec, 10),
			"--",
		}
		trampArgs = append(trampArgs, opts.Command...)
		cmd = exec.Command(selfBin, trampArgs...)
		cmd.Dir = opts.WorkDir

	default:
		tier = probe.TierGuarded
		cmd = exec.Command(opts.Command[0], opts.Command[1:]...)
		cmd.Dir = opts.WorkDir
	}

	cmd.Env = buildSanitizedEnv(os.Environ(), opts.TmpDir, opts.MaskSensitive, opts.AllowEnv)
	if opts.Stdin != nil {
		cmd.Stdin = opts.Stdin
	}

	var stdoutBuf, stderrBuf bytes.Buffer
	if opts.StreamStdout != nil {
		cmd.Stdout = io.MultiWriter(&stdoutBuf, opts.StreamStdout)
	} else {
		cmd.Stdout = &stdoutBuf
	}
	if opts.StreamStderr != nil {
		cmd.Stderr = io.MultiWriter(&stderrBuf, opts.StreamStderr)
	} else {
		cmd.Stderr = &stderrBuf
	}

	configureProcAttr(cmd)

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start sandboxed command: %w", err)
	}

	pid := cmd.Process.Pid
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- cmd.Wait()
	}()

	var waitErr error
	timedOut := false
	select {
	case waitErr = <-doneCh:
		killProcessGroup(pid)
	case <-runCtx.Done():
		timedOut = errors.Is(runCtx.Err(), context.DeadlineExceeded)
		killProcessGroup(pid)
		waitErr = <-doneCh
	}

	res := &ExecResult{
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		TierUsed: tier,
		NetMode:  netMode,
		Duration: time.Since(start),
		TimedOut: timedOut,
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = 1
		}
		if timedOut {
			res.ExitCode = 124
		}
	}
	return res, nil
}

func resolveTier(caps probe.Capabilities, opts ExecOptions) (probe.ContainmentTier, error) {
	if opts.ForceGuarded {
		return probe.TierGuarded, nil
	}
	req := strings.TrimSpace(strings.ToLower(opts.Tier))
	switch req {
	case "", "auto":
		if caps.BwrapUsable && caps.BwrapPath != "" {
			return probe.TierNamespace, nil
		}
		if caps.LandlockABI > 0 {
			return probe.TierLandlock, nil
		}
		return probe.TierGuarded, nil
	case "namespace":
		if !caps.BwrapUsable || caps.BwrapPath == "" {
			return "", errors.New("namespace tier requested but bwrap is unavailable on this host")
		}
		return probe.TierNamespace, nil
	case "landlock":
		if caps.LandlockABI <= 0 {
			return "", errors.New("landlock tier requested but Linux Landlock LSM is unavailable on this host")
		}
		return probe.TierLandlock, nil
	case "guarded":
		return probe.TierGuarded, nil
	default:
		return "", fmt.Errorf("invalid containment tier %q (expected auto|namespace|landlock|guarded)", opts.Tier)
	}
}

func buildBwrapArgs(sourceDir, workDir, tmpDir, netMode string, maskSensitive bool, command []string) []string {
	args := []string{
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--bind", tmpDir, "/tmp",
	}
	if maskSensitive {
		// Hide the live host source directory so sandboxed commands cannot read host .env or live files.
		if srcClean := filepath.Clean(sourceDir); srcClean != "" && srcClean != "/" && srcClean != "." {
			if st, err := os.Stat(srcClean); err == nil && st.IsDir() {
				args = append(args, "--tmpfs", srcClean)
			}
		}
		// Mask sensitive user credential directories and files on the host.
		if home, err := os.UserHomeDir(); err == nil && home != "" && home != "/" {
			for _, relDir := range []string{".ssh", ".aws", ".gnupg", ".docker", ".kube", filepath.Join(".config", "gh")} {
				target := filepath.Join(home, relDir)
				if st, err := os.Stat(target); err == nil && st.IsDir() {
					args = append(args, "--tmpfs", target)
				}
			}
			for _, relFile := range []string{".netrc", ".git-credentials"} {
				target := filepath.Join(home, relFile)
				if st, err := os.Stat(target); err == nil && st.Mode().IsRegular() {
					args = append(args, "--ro-bind", "/dev/null", target)
				}
			}
		}
	}
	args = append(args,
		"--bind", workDir, workDir,
		"--bind", tmpDir, tmpDir,
		"--chdir", workDir,
		"--unshare-pid",
		"--unshare-ipc",
		"--die-with-parent",
	)
	if netMode == "none" || netMode == "loopback" {
		args = append(args, "--unshare-net")
	}
	args = append(args, "--")
	args = append(args, command...)
	return args
}

func buildSanitizedEnv(hostEnv []string, tmpDir string, maskSensitive bool, allowList []string) []string {
	allowed := make(map[string]bool, len(allowList))
	for _, k := range allowList {
		k = strings.TrimSpace(k)
		if k != "" {
			allowed[k] = true
		}
	}

	goCache := filepath.Join(tmpDir, "go-build")
	_ = os.MkdirAll(goCache, 0o700)

	out := make([]string, 0, len(hostEnv)+5)
	for _, kv := range hostEnv {
		idx := strings.IndexByte(kv, '=')
		if idx <= 0 {
			continue
		}
		key := kv[:idx]
		if key == "TMPDIR" || key == "TEMP" || key == "TMP" || key == "GOCACHE" {
			continue
		}
		if maskSensitive && !allowed[key] && isSensitiveEnvKey(key) {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"TMPDIR="+tmpDir,
		"TEMP="+tmpDir,
		"TMP="+tmpDir,
		"GOCACHE="+goCache,
		"FORKBOX_SANDBOX=1",
	)
	return out
}

func isSensitiveEnvKey(key string) bool {
	u := strings.ToUpper(key)
	for _, prefix := range []string{
		"AWS_", "OPENAI_", "ANTHROPIC_", "GEMINI_", "GOOGLE_API", "GOOGLE_CLOUD",
		"GITHUB_TOKEN", "GH_TOKEN", "GITLAB_TOKEN", "NPM_TOKEN", "PYPI_TOKEN",
		"SLACK_", "TELEGRAM_", "STRIPE_", "CLOUDFLARE_", "DOCKER_AUTH",
	} {
		if strings.HasPrefix(u, prefix) {
			return true
		}
	}
	for _, suffix := range []string{
		"_SECRET", "_TOKEN", "_PASSWORD", "_PASSWD", "_API_KEY", "_APIKEY", "_PRIVATE_KEY", "_CREDENTIAL", "_CREDENTIALS",
	} {
		if strings.HasSuffix(u, suffix) {
			return true
		}
	}
	switch u {
	case "DATABASE_URL", "REDIS_URL", "POSTGRES_URL", "MYSQL_URL", "MONGO_URI", "SECRET_KEY":
		return true
	}
	return false
}
