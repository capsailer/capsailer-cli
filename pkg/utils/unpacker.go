package utils

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// UnpackOptions defines options for unpacking
type UnpackOptions struct {
	BundlePath string
	OutputDir  string
	// Quiet suppresses progress messages. Errors are still returned.
	Quiet bool
}

// Unpacker handles extracting capsailer bundles
type Unpacker struct {
	Options UnpackOptions
}

// NewUnpacker creates a new Unpacker instance
func NewUnpacker(options UnpackOptions) *Unpacker {
	// Set defaults if needed
	if options.OutputDir == "" {
		options.OutputDir = "."
	}

	return &Unpacker{
		Options: options,
	}
}

// Unpack extracts a bundle to a directory.
//
// The bundle may be a gzip-compressed or a plain tar file. Entries that would
// be written outside the output directory (absolute paths, "..", or symlinks
// pointing outside) are rejected, so an untrusted bundle cannot overwrite
// files elsewhere on disk.
func (u *Unpacker) Unpack() error {
	// Validate bundle path
	if u.Options.BundlePath == "" {
		return fmt.Errorf("bundle path is required")
	}

	// Check if bundle exists
	if _, err := os.Stat(u.Options.BundlePath); os.IsNotExist(err) {
		return fmt.Errorf("bundle file '%s' does not exist", u.Options.BundlePath)
	}

	outDir, err := filepath.Abs(u.Options.OutputDir)
	if err != nil {
		return fmt.Errorf("invalid output directory: %w", err)
	}

	// Create output directory if it doesn't exist
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	file, err := os.Open(u.Options.BundlePath)
	if err != nil {
		return fmt.Errorf("failed to open bundle: %w", err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "Error closing file: %v\n", err)
		}
	}()

	// Accept both tar.gz and plain tar, decided by the gzip magic number.
	var reader io.Reader
	buffered := bufio.NewReader(file)
	if magic, err := buffered.Peek(2); err == nil && magic[0] == 0x1f && magic[1] == 0x8b {
		gzr, err := gzip.NewReader(buffered)
		if err != nil {
			return fmt.Errorf("failed to create gzip reader: %w", err)
		}
		defer func() {
			if err := gzr.Close(); err != nil {
				fmt.Fprintf(os.Stderr, "Error closing gzip reader: %v\n", err)
			}
		}()
		reader = gzr
	} else {
		reader = buffered
	}

	tr := tar.NewReader(reader)

	// Extract each file
	for {
		header, err := tr.Next()
		if err == io.EOF {
			break // End of archive
		}
		if err != nil {
			return fmt.Errorf("failed to read tar header: %w", err)
		}

		target, err := safeJoin(outDir, header.Name)
		if err != nil {
			return fmt.Errorf("refusing to extract '%s': %w", header.Name, err)
		}

		// Handle based on file type
		switch header.Typeflag {
		case tar.TypeDir:
			// Create directory
			if err := os.MkdirAll(target, 0755); err != nil {
				return fmt.Errorf("failed to create directory '%s': %w", target, err)
			}

		case tar.TypeReg:
			// Create directory for file if it doesn't exist
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return fmt.Errorf("failed to create directory for file '%s': %w", target, err)
			}

			// Permission bits only: setuid, setgid and sticky are dropped.
			if err := writeFile(target, tr, os.FileMode(header.Mode).Perm()); err != nil {
				return err
			}

		case tar.TypeSymlink:
			if err := checkSymlink(outDir, target, header.Linkname); err != nil {
				return fmt.Errorf("refusing to extract symlink '%s': %w", header.Name, err)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return fmt.Errorf("failed to create directory for symlink '%s': %w", target, err)
			}
			if err := os.Symlink(header.Linkname, target); err != nil {
				return fmt.Errorf("failed to create symlink '%s': %w", target, err)
			}

		default:
			// Skip other types
			if !u.Options.Quiet {
				fmt.Printf("Skipping unsupported file type for '%s'\n", header.Name)
			}
		}
	}

	if !u.Options.Quiet {
		fmt.Printf("Bundle extracted to '%s'\n", outDir)
	}
	return nil
}

// writeFile creates or truncates target and copies r into it.
func writeFile(target string, r io.Reader, perm os.FileMode) (err error) {
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return fmt.Errorf("failed to create file '%s': %w", target, err)
	}
	defer func() {
		if closeErr := f.Close(); closeErr != nil && err == nil {
			err = fmt.Errorf("failed to close file '%s': %w", target, closeErr)
		}
	}()

	if _, err := io.Copy(f, r); err != nil {
		return fmt.Errorf("failed to write to file '%s': %w", target, err)
	}
	return nil
}

// safeJoin joins an archive entry name onto base and returns an error if the
// result would not stay inside base.
func safeJoin(base, name string) (string, error) {
	// Archive names always use forward slashes, regardless of the host OS.
	if name == "" {
		return "", errors.New("empty path")
	}
	if strings.HasPrefix(name, "/") || strings.HasPrefix(name, `\`) || filepath.IsAbs(name) || filepath.VolumeName(name) != "" {
		return "", errors.New("absolute path")
	}

	clean := path.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("path escapes the output directory")
	}

	target := filepath.Join(base, filepath.FromSlash(clean))
	if !within(base, target) {
		return "", errors.New("path escapes the output directory")
	}
	return target, nil
}

// checkSymlink rejects symlinks whose destination lies outside base.
func checkSymlink(base, linkPath, linkname string) error {
	if linkname == "" {
		return errors.New("empty link target")
	}
	if strings.HasPrefix(linkname, "/") || strings.HasPrefix(linkname, `\`) || filepath.IsAbs(linkname) || filepath.VolumeName(linkname) != "" {
		return errors.New("absolute link target")
	}
	resolved := filepath.Join(filepath.Dir(linkPath), filepath.FromSlash(linkname))
	if !within(base, resolved) {
		return errors.New("link target escapes the output directory")
	}
	return nil
}

// within reports whether target is base itself or a path below it.
func within(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}
