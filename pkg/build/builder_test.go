package build

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

func TestParsePlatform(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"", "linux/amd64", false},
		{"linux/arm64", "linux/arm64", false},
		{" linux/arm64 ", "linux/arm64", false},
		{"linux/arm/v7", "linux/arm/v7", false},
		{"windows/amd64", "windows/amd64", false},
		{"arm64", "", true},
		{"linux/", "", true},
		{"/amd64", "", true},
		{"a/b/c/d", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			p, err := ParsePlatform(tt.in)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParsePlatform(%q) = %v, want an error", tt.in, p)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if p.String() != tt.want {
				t.Errorf("ParsePlatform(%q) = %s, want %s", tt.in, p, tt.want)
			}
		})
	}
}

// platformImage returns a random image that declares the given platform.
func platformImage(t *testing.T, arch string) v1.Image {
	t.Helper()
	img, err := random.Image(256, 1)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	cfg = cfg.DeepCopy()
	cfg.OS, cfg.Architecture = "linux", arch
	img, err = mutate.ConfigFile(img, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

func startRegistry(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(registry.New())
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// pushIndex publishes a multi-architecture image and returns its reference.
func pushIndex(t *testing.T, host string) string {
	t.Helper()
	idx := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: platformImage(t, "amd64"), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "amd64"}}},
		mutate.IndexAddendum{Add: platformImage(t, "arm64"), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: "arm64", Variant: "v8"}}},
	)
	ref := host + "/team/multi:1"
	tag, err := name.NewTag(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(tag, idx); err != nil {
		t.Fatal(err)
	}
	return ref
}

func savedArchitecture(t *testing.T, dir, ref string) string {
	t.Helper()
	safe := strings.NewReplacer("/", "_", ":", "_").Replace(ref)
	img, err := tarball.ImageFromPath(filepath.Join(dir, safe+".tar"), nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	return cfg.OS + "/" + cfg.Architecture
}

func TestDownloadImagePlatform(t *testing.T) {
	host := startRegistry(t)
	ref := pushIndex(t, host)

	for _, want := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(want, func(t *testing.T) {
			p, err := ParsePlatform(want)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			b := NewBuilder(BuildOptions{})
			if err := b.downloadImage(ref, dir, p); err != nil {
				t.Fatalf("downloadImage: %v", err)
			}
			if got := savedArchitecture(t, dir, ref); got != want {
				t.Errorf("bundle holds %s, want %s", got, want)
			}
		})
	}
}

func TestDownloadImageRejectsOtherPlatform(t *testing.T) {
	// A single-architecture image is served whatever platform is asked for, so
	// the builder has to notice the mismatch itself.
	host := startRegistry(t)
	tag, _ := name.NewTag(host + "/team/arm-only:1")
	if err := remote.Write(tag, platformImage(t, "arm64")); err != nil {
		t.Fatal(err)
	}

	p, _ := ParsePlatform("linux/amd64")
	err := NewBuilder(BuildOptions{}).downloadImage(tag.String(), t.TempDir(), p)
	if err == nil || !strings.Contains(err.Error(), "linux/arm64") || !strings.Contains(err.Error(), "linux/amd64") {
		t.Fatalf("error = %v, want a message naming both platforms", err)
	}

	p, _ = ParsePlatform("linux/arm64")
	if err := NewBuilder(BuildOptions{}).downloadImage(tag.String(), t.TempDir(), p); err != nil {
		t.Errorf("matching platform rejected: %v", err)
	}
}

func TestBuildRejectsBadPlatformBeforeDownloading(t *testing.T) {
	err := NewBuilder(BuildOptions{ManifestPath: "does-not-exist.yaml", Platform: "arm64"}).Build()
	if err == nil || !strings.Contains(err.Error(), "invalid platform") {
		t.Fatalf("error = %v, want an invalid platform error", err)
	}
}
