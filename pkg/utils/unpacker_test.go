package utils

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type entry struct {
	name     string
	typeflag byte
	body     string
	link     string
	mode     int64
}

// writeBundle writes the entries to a tar (gzip-compressed if gz is true).
func writeBundle(t *testing.T, path string, gz bool, entries []entry) {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	var tw *tar.Writer
	if gz {
		gw := gzip.NewWriter(f)
		defer func() { _ = gw.Close() }()
		tw = tar.NewWriter(gw)
	} else {
		tw = tar.NewWriter(f)
	}
	defer func() { _ = tw.Close() }()

	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		h := &tar.Header{Name: e.name, Typeflag: e.typeflag, Mode: mode, Linkname: e.link}
		if e.typeflag == tar.TypeReg {
			h.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func unpack(t *testing.T, bundle, out string) error {
	t.Helper()
	return NewUnpacker(UnpackOptions{BundlePath: bundle, OutputDir: out, Quiet: true}).Unpack()
}

func TestUnpackExtractsFilesAndDirs(t *testing.T) {
	for _, gz := range []bool{true, false} {
		dir := t.TempDir()
		bundle := filepath.Join(dir, "bundle")
		out := filepath.Join(dir, "out")

		writeBundle(t, bundle, gz, []entry{
			{name: ".", typeflag: tar.TypeDir, mode: 0o755},
			{name: "images", typeflag: tar.TypeDir, mode: 0o755},
			{name: "images/a.tar", typeflag: tar.TypeReg, body: "image-data"},
			{name: "manifest.yaml", typeflag: tar.TypeReg, body: "images: []"},
		})

		if err := unpack(t, bundle, out); err != nil {
			t.Fatalf("gzip=%v: %v", gz, err)
		}

		got, err := os.ReadFile(filepath.Join(out, "images", "a.tar"))
		if err != nil || string(got) != "image-data" {
			t.Errorf("gzip=%v: images/a.tar = %q, %v", gz, got, err)
		}
		if _, err := os.Stat(filepath.Join(out, "manifest.yaml")); err != nil {
			t.Errorf("gzip=%v: manifest.yaml missing: %v", gz, err)
		}
	}
}

func TestUnpackRejectsEscapingPaths(t *testing.T) {
	tests := []struct {
		name  string
		entry string
	}{
		{"parent directory", "../evil.txt"},
		{"nested parent directory", "images/../../evil.txt"},
		{"absolute path", "/tmp/capsailer-evil.txt"},
		{"parent only", ".."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			out := filepath.Join(root, "out")
			bundle := filepath.Join(root, "bundle.tar.gz")
			writeBundle(t, bundle, true, []entry{
				{name: tt.entry, typeflag: tar.TypeReg, body: "pwned"},
			})

			err := unpack(t, bundle, out)
			if err == nil {
				t.Fatal("expected an error")
			}
			if !strings.Contains(err.Error(), "refusing to extract") {
				t.Errorf("unexpected error: %v", err)
			}
			if _, statErr := os.Stat(filepath.Join(root, "evil.txt")); statErr == nil {
				t.Error("a file was written outside the output directory")
			}
		})
	}
}

func TestUnpackSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need extra privileges on Windows")
	}

	t.Run("escaping link is rejected", func(t *testing.T) {
		root := t.TempDir()
		out := filepath.Join(root, "out")
		bundle := filepath.Join(root, "bundle.tar.gz")
		writeBundle(t, bundle, true, []entry{
			{name: "link", typeflag: tar.TypeSymlink, link: "../outside"},
		})

		if err := unpack(t, bundle, out); err == nil {
			t.Fatal("expected an error for a symlink pointing outside the output directory")
		}
		if _, err := os.Lstat(filepath.Join(out, "link")); err == nil {
			t.Error("the symlink was created")
		}
	})

	t.Run("absolute link is rejected", func(t *testing.T) {
		root := t.TempDir()
		bundle := filepath.Join(root, "bundle.tar.gz")
		writeBundle(t, bundle, true, []entry{
			{name: "link", typeflag: tar.TypeSymlink, link: "/etc/passwd"},
		})
		if err := unpack(t, bundle, filepath.Join(root, "out")); err == nil {
			t.Fatal("expected an error for an absolute symlink")
		}
	})

	t.Run("link inside the output directory is allowed", func(t *testing.T) {
		root := t.TempDir()
		out := filepath.Join(root, "out")
		bundle := filepath.Join(root, "bundle.tar.gz")
		writeBundle(t, bundle, true, []entry{
			{name: "charts", typeflag: tar.TypeDir, mode: 0o755},
			{name: "charts/a.tgz", typeflag: tar.TypeReg, body: "chart"},
			{name: "charts/latest.tgz", typeflag: tar.TypeSymlink, link: "a.tgz"},
		})

		if err := unpack(t, bundle, out); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(out, "charts", "latest.tgz"))
		if err != nil || string(got) != "chart" {
			t.Errorf("read through symlink = %q, %v", got, err)
		}
	})
}

func TestUnpackTruncatesExistingFiles(t *testing.T) {
	root := t.TempDir()
	out := filepath.Join(root, "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "manifest.yaml"), []byte("a much longer previous version of the file"), 0o644); err != nil {
		t.Fatal(err)
	}

	bundle := filepath.Join(root, "bundle.tar.gz")
	writeBundle(t, bundle, true, []entry{
		{name: "manifest.yaml", typeflag: tar.TypeReg, body: "short"},
	})
	if err := unpack(t, bundle, out); err != nil {
		t.Fatal(err)
	}

	got, _ := os.ReadFile(filepath.Join(out, "manifest.yaml"))
	if string(got) != "short" {
		t.Errorf("file content = %q, want %q (no leftover bytes)", got, "short")
	}
}

func TestUnpackDropsSpecialModeBits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not meaningful on Windows")
	}
	root := t.TempDir()
	out := filepath.Join(root, "out")
	bundle := filepath.Join(root, "bundle.tar.gz")
	// 04755 is setuid + rwxr-xr-x.
	writeBundle(t, bundle, true, []entry{
		{name: "tool", typeflag: tar.TypeReg, body: "x", mode: 0o4755},
	})
	if err := unpack(t, bundle, out); err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(filepath.Join(out, "tool"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSetuid != 0 {
		t.Error("setuid bit was preserved")
	}
}

func TestUnpackErrors(t *testing.T) {
	if err := NewUnpacker(UnpackOptions{}).Unpack(); err == nil {
		t.Error("expected an error without a bundle path")
	}
	if err := unpack(t, filepath.Join(t.TempDir(), "missing.tar.gz"), t.TempDir()); err == nil {
		t.Error("expected an error for a missing bundle")
	}
}
