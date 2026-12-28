package manifest

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// EntryKind distinguishes regular files from symlinks in a tree manifest.
type EntryKind string

const (
	KindFile    EntryKind = "file"
	KindSymlink EntryKind = "symlink"
)

// Entry captures the base-state fingerprint of a single workspace file or symlink.
type Entry struct {
	Path            string    `json:"path"`
	Kind            EntryKind `json:"kind"`
	Mode            uint32    `json:"mode"`
	Size            int64     `json:"size"`
	ModTimeUnixNano int64     `json:"mtime_ns"`
	SHA256          string    `json:"sha256,omitempty"`
	LinkTarget      string    `json:"link_target,omitempty"`
}

// Manifest is the immutable snapshot captured at fork time for 3-way diff and apply.
type Manifest struct {
	Version        int              `json:"version"`
	CreatedAt      time.Time        `json:"created_at"`
	IgnorePatterns []string         `json:"ignore_patterns"`
	MaskedPaths    map[string]bool  `json:"masked_paths"`
	Entries        map[string]Entry `json:"entries"`
}

var defaultIgnoreDirs = map[string]bool{
	".git":          true,
	"node_modules":  true,
	"target":        true,
	".venv":         true,
	"venv":          true,
	"__pycache__":   true,
	".pytest_cache": true,
	".mypy_cache":   true,
	".ruff_cache":   true,
	".next":         true,
	".nuxt":         true,
	".turbo":        true,
}

// IsSecretPath reports whether relSlash matches a default sensitive credential path.
func IsSecretPath(relSlash string) bool {
	clean := strings.TrimPrefix(path.Clean(relSlash), "./")
	base := path.Base(clean)
	lower := strings.ToLower(base)

	if lower == ".env" || strings.HasPrefix(lower, ".env.") {
		// Allow explicitly non-secret templates like .env.example / .env.sample / .env.template
		if lower == ".env.example" || lower == ".env.sample" || lower == ".env.template" {
			return false
		}
		return true
	}
	if strings.HasSuffix(lower, ".pem") || strings.HasSuffix(lower, ".key") || strings.HasSuffix(lower, ".p12") || strings.HasSuffix(lower, ".pfx") {
		return true
	}
	if lower == "id_rsa" || lower == "id_ed25519" || lower == "id_ecdsa" {
		return true
	}
	parts := strings.Split(clean, "/")
	for _, p := range parts {
		pl := strings.ToLower(p)
		if pl == ".secrets" || pl == ".aws" || pl == ".ssh" {
			return true
		}
	}
	return false
}

// Capture builds a Manifest of rootDir, recording masked secret paths and ignoring
// common build artifact directories plus root .gitignore patterns.
func Capture(rootDir string, maskSecrets bool) (*Manifest, error) {
	ignorePatterns := loadGitIgnorePatterns(rootDir)
	m := &Manifest{
		Version:        1,
		CreatedAt:      time.Now().UTC(),
		IgnorePatterns: ignorePatterns,
		MaskedPaths:    make(map[string]bool),
		Entries:        make(map[string]Entry),
	}

	err := walkTracked(rootDir, ignorePatterns, maskSecrets, m.MaskedPaths, nil, func(relSlash string, e Entry) error {
		m.Entries[relSlash] = e
		return nil
	})
	if err != nil {
		return nil, err
	}
	return m, nil
}

// Save writes the manifest atomically with 0600 permissions.
func (m *Manifest) Save(filePath string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomic(filePath, data, 0o600)
}

// Load reads a Manifest from disk.
func Load(filePath string) (*Manifest, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.MaskedPaths == nil {
		m.MaskedPaths = make(map[string]bool)
	}
	if m.Entries == nil {
		m.Entries = make(map[string]Entry)
	}
	return &m, nil
}

func isMaskedPath(relSlash string, masked map[string]bool) bool {
	if len(masked) == 0 {
		return false
	}
	if masked[relSlash] {
		return true
	}
	for p := range masked {
		if strings.HasPrefix(relSlash, p+"/") {
			return true
		}
	}
	return false
}

func walkTracked(rootDir string, ignorePatterns []string, maskSecrets bool, masked map[string]bool, baseEntries map[string]Entry, visit func(relSlash string, e Entry) error) error {
	rootClean := filepath.Clean(rootDir)
	return filepath.WalkDir(rootClean, func(fullPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(rootClean, fullPath)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)

		if d.IsDir() {
			if defaultIgnoreDirs[d.Name()] || matchesIgnore(relSlash, true, ignorePatterns) {
				return filepath.SkipDir
			}
			if maskSecrets && IsSecretPath(relSlash) {
				if masked != nil {
					masked[relSlash] = true
				}
				return filepath.SkipDir
			}
			return nil
		}

		if matchesIgnore(relSlash, false, ignorePatterns) {
			return nil
		}
		if maskSecrets && IsSecretPath(relSlash) {
			if masked != nil {
				masked[relSlash] = true
			}
			return nil
		}
		if isMaskedPath(relSlash, masked) {
			return nil
		}

		typ := d.Type()
		if typ&fs.ModeSymlink != 0 {
			target, err := os.Readlink(fullPath)
			if err != nil {
				return err
			}
			return visit(relSlash, Entry{
				Path:       relSlash,
				Kind:       KindSymlink,
				Mode:       uint32(fs.ModeSymlink | 0o777),
				LinkTarget: target,
			})
		}
		if !typ.IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		sum := ""
		if baseEntries != nil {
			if prev, ok := baseEntries[relSlash]; ok && prev.Kind == KindFile && prev.Size == info.Size() && prev.ModTimeUnixNano == info.ModTime().UnixNano() {
				sum = prev.SHA256
			}
		}
		if sum == "" {
			sum, err = hashFileSHA256(fullPath)
			if err != nil {
				return err
			}
		}
		return visit(relSlash, Entry{
			Path:            relSlash,
			Kind:            KindFile,
			Mode:            uint32(info.Mode().Perm()),
			Size:            info.Size(),
			ModTimeUnixNano: info.ModTime().UnixNano(),
			SHA256:          sum,
		})
	})
}

func hashFileSHA256(filePath string) (string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func loadGitIgnorePatterns(rootDir string) []string {
	f, err := os.Open(filepath.Join(rootDir, ".gitignore"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var patterns []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "!") {
			continue
		}
		patterns = append(patterns, line)
	}
	return patterns
}

func matchesIgnore(relSlash string, isDir bool, patterns []string) bool {
	base := path.Base(relSlash)
	for _, raw := range patterns {
		dirOnly := strings.HasSuffix(raw, "/")
		pat := strings.TrimSuffix(raw, "/")
		pat = strings.TrimPrefix(pat, "/")
		if pat == "" {
			continue
		}
		if dirOnly && !isDir {
			if relSlash == pat || strings.HasPrefix(relSlash, pat+"/") {
				return true
			}
			continue
		}
		if strings.Contains(pat, "/") {
			if ok, _ := path.Match(pat, relSlash); ok {
				return true
			}
			if isDir && relSlash == pat {
				return true
			}
		} else {
			if ok, _ := path.Match(pat, base); ok {
				return true
			}
		}
	}
	return false
}

func writeFileAtomic(dstPath string, data []byte, mode fs.FileMode) error {
	dir := filepath.Dir(dstPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".forkbox-tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ChangeKind classifies a file delta between Base Manifest and sandbox workdir.
type ChangeKind string

const (
	ChangeAdded    ChangeKind = "added"
	ChangeModified ChangeKind = "modified"
	ChangeDeleted  ChangeKind = "deleted"
)

// FileChange describes one changed file or symlink.
type FileChange struct {
	Path      string     `json:"path"`
	Kind      ChangeKind `json:"kind"`
	EntryKind EntryKind  `json:"entry_kind"`
	Mode      uint32     `json:"mode,omitempty"`
	Added     int        `json:"added_lines,omitempty"`
	Removed   int        `json:"removed_lines,omitempty"`
	Binary    bool       `json:"binary,omitempty"`
	Patch     string     `json:"patch,omitempty"`
}

// DiffReport aggregates all changes between a Base Manifest and sandbox workdir.
type DiffReport struct {
	Changes      []FileChange `json:"changes"`
	TotalAdded   int          `json:"total_added"`
	TotalRemoved int          `json:"total_removed"`
}

// ComputeDiff compares workDir against base and builds git-compatible unified diffs.
func ComputeDiff(base *Manifest, workDir string) (*DiffReport, error) {
	if base == nil {
		return nil, errors.New("nil base manifest")
	}
	current := make(map[string]Entry)
	err := walkTracked(workDir, base.IgnorePatterns, false, base.MaskedPaths, base.Entries, func(relSlash string, e Entry) error {
		current[relSlash] = e
		return nil
	})
	if err != nil {
		return nil, err
	}

	pathSet := make(map[string]struct{}, len(base.Entries)+len(current))
	for p := range base.Entries {
		pathSet[p] = struct{}{}
	}
	for p := range current {
		pathSet[p] = struct{}{}
	}
	paths := make([]string, 0, len(pathSet))
	for p := range pathSet {
		paths = append(paths, p)
	}
	sort.Strings(paths)

	rep := &DiffReport{Changes: []FileChange{}}
	for _, p := range paths {
		if isMaskedPath(p, base.MaskedPaths) {
			continue
		}
		oldE, hadOld := base.Entries[p]
		newE, hasNew := current[p]

		switch {
		case !hadOld && hasNew:
			fc := FileChange{Path: p, Kind: ChangeAdded, EntryKind: newE.Kind, Mode: newE.Mode}
			if newE.Kind == KindFile {
				raw, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(p)))
				if err != nil {
					return nil, err
				}
				if isBinary(raw) {
					fc.Binary = true
					fc.Patch = fmt.Sprintf("diff --git a/%s b/%s\nnew file mode %06o\nBinary files /dev/null and b/%s differ\n", p, p, newE.Mode, p)
				} else {
					lines := splitLines(string(raw))
					fc.Added = len(lines)
					fc.Patch = formatAddedPatch(p, newE.Mode, lines)
				}
			} else {
				fc.Patch = fmt.Sprintf("diff --git a/%s b/%s\nnew symlink -> %s\n", p, p, newE.LinkTarget)
			}
			rep.TotalAdded += fc.Added
			rep.Changes = append(rep.Changes, fc)

		case hadOld && !hasNew:
			fc := FileChange{Path: p, Kind: ChangeDeleted, EntryKind: oldE.Kind, Mode: oldE.Mode}
			fc.Patch = fmt.Sprintf("diff --git a/%s b/%s\ndeleted file mode %06o\n--- a/%s\n+++ /dev/null\n", p, p, oldE.Mode, p)
			rep.Changes = append(rep.Changes, fc)

		case hadOld && hasNew:
			if oldE.Kind == newE.Kind && oldE.Mode == newE.Mode && oldE.SHA256 == newE.SHA256 && oldE.LinkTarget == newE.LinkTarget {
				continue
			}
			fc := FileChange{Path: p, Kind: ChangeModified, EntryKind: newE.Kind, Mode: newE.Mode}
			if newE.Kind == KindSymlink {
				fc.Patch = fmt.Sprintf("diff --git a/%s b/%s\nsymlink %s -> %s\n", p, p, oldE.LinkTarget, newE.LinkTarget)
			} else {
				newBytes, err := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(p)))
				if err != nil {
					return nil, err
				}
				if isBinary(newBytes) {
					fc.Binary = true
					fc.Patch = fmt.Sprintf("diff --git a/%s b/%s\nBinary files a/%s and b/%s differ\n", p, p, p, p)
				} else {
					fc.Patch = fmt.Sprintf("diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", p, p, p, p)
				}
			}
			rep.Changes = append(rep.Changes, fc)
		}
	}
	return rep, nil
}

// ComputeDiffWithHost enriches modified/deleted diffs with line-level hunks against hostDir.
func ComputeDiffWithHost(base *Manifest, workDir, hostDir string) (*DiffReport, error) {
	rep, err := ComputeDiff(base, workDir)
	if err != nil {
		return nil, err
	}
	rep.TotalAdded = 0
	rep.TotalRemoved = 0
	for i := range rep.Changes {
		fc := &rep.Changes[i]
		if fc.EntryKind != KindFile || fc.Binary {
			continue
		}
		switch fc.Kind {
		case ChangeModified:
			oldBytes, err1 := os.ReadFile(filepath.Join(hostDir, filepath.FromSlash(fc.Path)))
			newBytes, err2 := os.ReadFile(filepath.Join(workDir, filepath.FromSlash(fc.Path)))
			if err1 == nil && err2 == nil && !isBinary(oldBytes) && !isBinary(newBytes) {
				patch, add, rem := unifiedLineDiff(fc.Path, splitLines(string(oldBytes)), splitLines(string(newBytes)))
				fc.Patch = patch
				fc.Added = add
				fc.Removed = rem
			}
		case ChangeDeleted:
			oldBytes, err1 := os.ReadFile(filepath.Join(hostDir, filepath.FromSlash(fc.Path)))
			if err1 == nil && !isBinary(oldBytes) {
				lines := splitLines(string(oldBytes))
				fc.Removed = len(lines)
				fc.Patch = formatDeletedPatch(fc.Path, fc.Mode, lines)
			}
		}
		rep.TotalAdded += fc.Added
		rep.TotalRemoved += fc.Removed
	}
	return rep, nil
}

// ApplyOptions controls 3-way drift-checked apply back to hostDir.
type ApplyOptions struct {
	DryRun bool
	Force  bool
}

// ApplyResult summarizes an apply operation.
type ApplyResult struct {
	Applied   []FileChange `json:"applied"`
	Conflicts []string     `json:"conflicts"`
	DryRun    bool         `json:"dry_run"`
}

// ConflictError is returned when live host files drifted since fork time.
type ConflictError struct {
	Paths []string
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("host workspace drifted since fork on %d path(s): %s (re-run with --force to override)", len(e.Paths), strings.Join(e.Paths, ", "))
}

// Apply performs a 3-way conflict check (base vs live host vs sandbox) and atomically
// writes sandbox changes into hostDir. On conflict (without Force), hostDir is untouched.
func Apply(base *Manifest, workDir, hostDir string, opts ApplyOptions) (*ApplyResult, error) {
	rep, err := ComputeDiffWithHost(base, workDir, hostDir)
	if err != nil {
		return nil, err
	}
	res := &ApplyResult{
		Applied:   rep.Changes,
		Conflicts: []string{},
		DryRun:    opts.DryRun,
	}
	if len(rep.Changes) == 0 {
		return res, nil
	}

	hostClean := filepath.Clean(hostDir)
	for _, fc := range rep.Changes {
		if isMaskedPath(fc.Path, base.MaskedPaths) {
			continue
		}
		targetPath, err := safeJoin(hostClean, fc.Path)
		if err != nil {
			return nil, err
		}
		if err := ensureNoSymlinkParents(hostClean, fc.Path); err != nil {
			return nil, err
		}
		if (fc.Kind == ChangeAdded || fc.Kind == ChangeModified) && fc.EntryKind == KindSymlink {
			srcPath, err := safeJoin(filepath.Clean(workDir), fc.Path)
			if err != nil {
				return nil, err
			}
			linkTarget, err := os.Readlink(srcPath)
			if err != nil {
				return nil, err
			}
			if err := validateSymlinkTarget(hostClean, targetPath, linkTarget); err != nil {
				return nil, err
			}
		}
		if !opts.Force {
			drifted, err := checkHostDrift(base, fc, targetPath)
			if err != nil {
				return nil, err
			}
			if drifted {
				res.Conflicts = append(res.Conflicts, fc.Path)
			}
		}
	}
	if len(res.Conflicts) > 0 {
		return res, &ConflictError{Paths: res.Conflicts}
	}
	if opts.DryRun {
		return res, nil
	}

	// Pass 1: apply deletions first so file<->directory replacements never collide.
	for _, fc := range rep.Changes {
		if isMaskedPath(fc.Path, base.MaskedPaths) || fc.Kind != ChangeDeleted {
			continue
		}
		targetPath, err := safeJoin(hostClean, fc.Path)
		if err != nil {
			return nil, err
		}
		if err := os.Remove(targetPath); err != nil && !os.IsNotExist(err) {
			return nil, err
		}
	}

	// Pass 2: apply additions and modifications atomically.
	for _, fc := range rep.Changes {
		if isMaskedPath(fc.Path, base.MaskedPaths) || fc.Kind == ChangeDeleted {
			continue
		}
		targetPath, err := safeJoin(hostClean, fc.Path)
		if err != nil {
			return nil, err
		}
		if err := ensureNoSymlinkParents(hostClean, fc.Path); err != nil {
			return nil, err
		}
		srcPath, err := safeJoin(filepath.Clean(workDir), fc.Path)
		if err != nil {
			return nil, err
		}
		if fc.EntryKind == KindSymlink {
			linkTarget, err := os.Readlink(srcPath)
			if err != nil {
				return nil, err
			}
			if err := validateSymlinkTarget(hostClean, targetPath, linkTarget); err != nil {
				return nil, err
			}
			if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
				return nil, err
			}
			_ = os.Remove(targetPath)
			if err := os.Symlink(linkTarget, targetPath); err != nil {
				return nil, err
			}
		} else {
			data, err := os.ReadFile(srcPath)
			if err != nil {
				return nil, err
			}
			mode := fs.FileMode(fc.Mode)
			if mode == 0 {
				mode = 0o644
			}
			if err := writeFileAtomic(targetPath, data, mode); err != nil {
				return nil, err
			}
		}
	}
	return res, nil
}

func checkHostDrift(base *Manifest, fc FileChange, hostPath string) (bool, error) {
	info, err := os.Lstat(hostPath)
	switch fc.Kind {
	case ChangeAdded:
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		// File was created on host after fork.
		return true, nil
	case ChangeModified, ChangeDeleted:
		baseE, ok := base.Entries[fc.Path]
		if !ok {
			return false, nil
		}
		if os.IsNotExist(err) {
			// Host deleted it after fork.
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if baseE.Kind == KindSymlink {
			if info.Mode()&fs.ModeSymlink == 0 {
				return true, nil
			}
			t, err := os.Readlink(hostPath)
			if err != nil {
				return false, err
			}
			return t != baseE.LinkTarget, nil
		}
		if !info.Mode().IsRegular() {
			return true, nil
		}
		sum, err := hashFileSHA256(hostPath)
		if err != nil {
			return false, err
		}
		return sum != baseE.SHA256, nil
	}
	return false, nil
}

func safeJoin(baseDir, relSlash string) (string, error) {
	if relSlash == "" || strings.HasPrefix(relSlash, "/") || strings.Contains(relSlash, "\x00") {
		return "", fmt.Errorf("unsafe relative path: %q", relSlash)
	}
	joined := filepath.Clean(filepath.Join(baseDir, filepath.FromSlash(relSlash)))
	prefix := filepath.Clean(baseDir) + string(os.PathSeparator)
	if !strings.HasPrefix(joined, prefix) {
		return "", fmt.Errorf("path escapes workspace root: %q", relSlash)
	}
	return joined, nil
}

func isBinary(b []byte) bool {
	limit := len(b)
	if limit > 8000 {
		limit = 8000
	}
	for i := 0; i < limit; i++ {
		if b[i] == 0 {
			return true
		}
	}
	return false
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

func formatAddedPatch(p string, mode uint32, lines []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\nnew file mode %06o\n--- /dev/null\n+++ b/%s\n", p, p, mode, p)
	if len(lines) > 0 {
		fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
		for _, l := range lines {
			b.WriteByte('+')
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func formatDeletedPatch(p string, mode uint32, lines []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\ndeleted file mode %06o\n--- a/%s\n+++ /dev/null\n", p, p, mode, p)
	if len(lines) > 0 {
		fmt.Fprintf(&b, "@@ -1,%d +0,0 @@\n", len(lines))
		for _, l := range lines {
			b.WriteByte('-')
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func unifiedLineDiff(p string, oldLines, newLines []string) (string, int, int) {
	var b strings.Builder
	fmt.Fprintf(&b, "diff --git a/%s b/%s\n--- a/%s\n+++ b/%s\n", p, p, p, p)

	// Trim common prefix and suffix for compact, fast O(N*M) LCS on changed middle.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}
	if prefix == oldEnd && prefix == newEnd {
		return b.String(), 0, 0
	}

	const ctxLines = 3
	hunkOldStart := prefix - ctxLines
	if hunkOldStart < 0 {
		hunkOldStart = 0
	}
	hunkNewStart := hunkOldStart
	hunkOldEnd := oldEnd + ctxLines
	if hunkOldEnd > len(oldLines) {
		hunkOldEnd = len(oldLines)
	}
	hunkNewEnd := newEnd + ctxLines
	if hunkNewEnd > len(newLines) {
		hunkNewEnd = len(newLines)
	}

	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", hunkOldStart+1, hunkOldEnd-hunkOldStart, hunkNewStart+1, hunkNewEnd-hunkNewStart)
	for i := hunkOldStart; i < prefix; i++ {
		b.WriteByte(' ')
		b.WriteString(oldLines[i])
		b.WriteByte('\n')
	}
	removed := 0
	for i := prefix; i < oldEnd; i++ {
		b.WriteByte('-')
		b.WriteString(oldLines[i])
		b.WriteByte('\n')
		removed++
	}
	added := 0
	for i := prefix; i < newEnd; i++ {
		b.WriteByte('+')
		b.WriteString(newLines[i])
		b.WriteByte('\n')
		added++
	}
	for i := oldEnd; i < hunkOldEnd; i++ {
		b.WriteByte(' ')
		b.WriteString(oldLines[i])
		b.WriteByte('\n')
	}
	return b.String(), added, removed
}

func ensureNoSymlinkParents(hostClean, relSlash string) error {
	parts := strings.Split(relSlash, "/")
	cur := hostClean
	for i := 0; i < len(parts)-1; i++ {
		cur = filepath.Join(cur, parts[i])
		info, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("refusing to traverse symlink parent %q during apply", strings.Join(parts[:i+1], "/"))
		}
	}
	return nil
}

func validateSymlinkTarget(hostClean, targetPath, linkTarget string) error {
	if filepath.IsAbs(linkTarget) {
		return fmt.Errorf("refusing to apply absolute symlink %q -> %q", targetPath, linkTarget)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(targetPath), linkTarget))
	prefix := hostClean + string(os.PathSeparator)
	if resolved != hostClean && !strings.HasPrefix(resolved, prefix) {
		return fmt.Errorf("refusing to apply symlink escaping workspace: %q -> %q", targetPath, linkTarget)
	}
	return nil
}
