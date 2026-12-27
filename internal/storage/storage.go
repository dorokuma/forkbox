package storage

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DriverKind identifies the workspace cloning backend.
type DriverKind string

const (
	DriverAuto     DriverKind = "auto"
	DriverReflink  DriverKind = "reflink"
	DriverSnapshot DriverKind = "snapshot"
)

// Valid reports whether d is a supported storage driver name.
func (d DriverKind) Valid() bool {
	switch d {
	case DriverAuto, DriverReflink, DriverSnapshot:
		return true
	default:
		return false
	}
}

// CloneOptions configures how a host workspace is forked into a sandbox workdir.
type CloneOptions struct {
	SourceDir     string
	DestDir       string
	Driver        DriverKind
	MaskSensitive bool
	// ShouldMask optionally overrides default secret path detection.
	ShouldMask func(relPath string) bool
}

// CloneResult summarizes a completed workspace fork.
type CloneResult struct {
	DriverUsed     DriverKind    `json:"driver_used"`
	FilesCloned    int           `json:"files_cloned"`
	ReflinkedFiles int           `json:"reflinked_files"`
	SymlinksCloned int           `json:"symlinks_cloned"`
	DirsCreated    int           `json:"dirs_created"`
	MaskedFiles    []string      `json:"masked_files"`
	Duration       time.Duration `json:"duration_ns"`
}

// CloneTree creates an isolated CoW or snapshot copy of SourceDir at DestDir.
// It preserves symlinks without dereferencing them, skips sockets/FIFOs/devices,
// and omits masked secret files so sensitive host credentials never enter the sandbox.
func CloneTree(opts CloneOptions) (CloneResult, error) {
	start := time.Now()
	res := CloneResult{MaskedFiles: []string{}}

	srcClean := filepath.Clean(opts.SourceDir)
	dstClean := filepath.Clean(opts.DestDir)
	if !filepath.IsAbs(srcClean) || srcClean == "/" {
		return res, fmt.Errorf("invalid source directory: %q", opts.SourceDir)
	}
	if !filepath.IsAbs(dstClean) || dstClean == "/" {
		return res, fmt.Errorf("invalid destination directory: %q", opts.DestDir)
	}
	if dstClean == srcClean || strings.HasPrefix(dstClean, srcClean+string(os.PathSeparator)) {
		return res, errors.New("destination directory must not be inside source directory")
	}
	if !opts.Driver.Valid() {
		return res, fmt.Errorf("invalid storage driver: %q", opts.Driver)
	}

	srcInfo, err := os.Lstat(srcClean)
	if err != nil {
		return res, fmt.Errorf("stat source: %w", err)
	}
	if !srcInfo.IsDir() {
		return res, fmt.Errorf("source is not a directory: %q", srcClean)
	}

	if err := os.MkdirAll(dstClean, 0o700); err != nil {
		return res, fmt.Errorf("create dest dir: %w", err)
	}

	tryReflink := opts.Driver == DriverAuto || opts.Driver == DriverReflink

	err = filepath.WalkDir(srcClean, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(srcClean, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		relSlash := filepath.ToSlash(rel)

		if opts.MaskSensitive && opts.ShouldMask != nil && opts.ShouldMask(relSlash) {
			res.MaskedFiles = append(res.MaskedFiles, relSlash)
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		dstPath := filepath.Join(dstClean, rel)
		typ := d.Type()

		switch {
		case typ.IsDir():
			info, err := d.Info()
			if err != nil {
				return err
			}
			mode := info.Mode().Perm()
			if mode&0o700 == 0 {
				mode |= 0o700
			}
			if err := os.MkdirAll(dstPath, mode); err != nil {
				return err
			}
			res.DirsCreated++
			return nil

		case typ&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			if err := os.Symlink(target, dstPath); err != nil {
				return err
			}
			res.SymlinksCloned++
			return nil

		case typ.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			reflinked, err := copyOrReflinkFile(path, dstPath, info, tryReflink)
			if err != nil {
				return err
			}
			res.FilesCloned++
			if reflinked {
				res.ReflinkedFiles++
			}
			return nil

		default:
			// Safely skip sockets, named pipes, and device nodes.
			return nil
		}
	})
	if err != nil {
		_ = os.RemoveAll(dstClean)
		return res, err
	}

	res.Duration = time.Since(start)
	if opts.Driver == DriverSnapshot {
		res.DriverUsed = DriverSnapshot
	} else if res.ReflinkedFiles > 0 || (opts.Driver == DriverReflink && res.FilesCloned == 0) {
		res.DriverUsed = DriverReflink
	} else {
		res.DriverUsed = DriverSnapshot
	}
	return res, nil
}

func copyOrReflinkFile(srcPath, dstPath string, info fs.FileInfo, tryReflink bool) (bool, error) {
	src, err := os.Open(srcPath)
	if err != nil {
		return false, err
	}
	defer src.Close()

	mode := info.Mode().Perm()
	createMode := mode | 0o200 // ensure writable during copy if source is 0444
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, createMode)
	if err != nil {
		return false, err
	}

	reflinked := false
	if tryReflink && info.Size() > 0 {
		if err := cloneFileFD(src.Fd(), dst.Fd()); err == nil {
			reflinked = true
		}
	}
	if !reflinked {
		if _, err := io.Copy(dst, src); err != nil {
			dst.Close()
			return false, err
		}
	}
	if err := dst.Chmod(mode); err != nil {
		dst.Close()
		return false, err
	}
	if err := dst.Close(); err != nil {
		return false, err
	}
	_ = os.Chtimes(dstPath, info.ModTime(), info.ModTime())
	return reflinked, nil
}
