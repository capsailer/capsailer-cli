package dockerarchive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// writeArchive writes a `docker save` style archive in which every ref in tags
// is a short, unqualified name. Refs that map to the same image end up as one
// manifest.json entry with several RepoTags.
func writeArchive(t *testing.T, dir string, tags map[string]v1.Image) string {
	t.Helper()

	refs := map[name.Tag]v1.Image{}
	for raw, img := range tags {
		tag, err := name.NewTag(raw)
		if err != nil {
			t.Fatalf("name.NewTag(%q): %v", raw, err)
		}
		refs[tag] = img
	}

	path := filepath.Join(dir, "vendor.tar")
	if err := tarball.MultiWriteToFile(path, refs); err != nil {
		t.Fatalf("writing archive: %v", err)
	}
	return path
}

func mustImage(t *testing.T) v1.Image {
	t.Helper()
	img, err := random.Image(1024, 2)
	if err != nil {
		t.Fatalf("random.Image: %v", err)
	}
	return img
}

// vendorArchive mimics the Nutanix bundle: one entry with two tags for the same
// image plus a second, separate image.
func vendorArchive(t *testing.T) string {
	t.Helper()
	ui := mustImage(t)
	api := mustImage(t)
	return writeArchive(t, t.TempDir(), map[string]v1.Image{
		"nutanix/nai-inference-ui:v2.8.1": ui,
		"nutanix/nai-ui-alias:v2.8.1":     ui,
		"nutanix/nai-api:v2.8.1":          api,
	})
}

func startRegistry(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(registry.New())
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func TestIsDockerArchive(t *testing.T) {
	dir := t.TempDir()

	if ok, err := IsDockerArchive(vendorArchive(t)); err != nil || !ok {
		t.Errorf("docker archive: got (%v, %v), want (true, nil)", ok, err)
	}

	notTar := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notTar, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if ok, err := IsDockerArchive(notTar); err != nil || ok {
		t.Errorf("text file: got (%v, %v), want (false, nil)", ok, err)
	}

	if ok, err := IsDockerArchive(dir); err != nil || ok {
		t.Errorf("directory: got (%v, %v), want (false, nil)", ok, err)
	}

	if _, err := IsDockerArchive(filepath.Join(dir, "missing.tar")); err == nil {
		t.Error("missing file: expected an error")
	}
}

func TestListImages(t *testing.T) {
	images, err := ListImages(FileOpener(vendorArchive(t)))
	if err != nil {
		t.Fatalf("ListImages: %v", err)
	}
	if len(images) != 2 {
		t.Fatalf("got %d entries, want 2 (one per image)", len(images))
	}

	tagCounts := map[int]bool{}
	for _, img := range images {
		tagCounts[len(img.RepoTags)] = true
		for _, tag := range img.RepoTags {
			if strings.Contains(strings.SplitN(tag, "/", 2)[0], ".") {
				t.Errorf("RepoTag %q unexpectedly has a registry", tag)
			}
		}
	}
	if !tagCounts[1] || !tagCounts[2] {
		t.Errorf("expected one entry with 1 tag and one with 2 tags, got %v", tagCounts)
	}
}

func TestNormalizeRepoTag(t *testing.T) {
	tests := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"nutanix/nai-api:v2.8.1", "index.docker.io/nutanix/nai-api:v2.8.1", false},
		{"nginx", "index.docker.io/library/nginx:latest", false},
		{"quay.io/foo/bar:1", "quay.io/foo/bar:1", false},
		{"nginx@sha256:" + strings.Repeat("a", 64), "", true},
		{"", "", true},
		{"<none>:<none>", "", true},
	}
	for _, tt := range tests {
		got, err := NormalizeRepoTag(tt.raw)
		if (err != nil) != tt.wantErr {
			t.Errorf("NormalizeRepoTag(%q) error = %v, wantErr %v", tt.raw, err, tt.wantErr)
			continue
		}
		if err == nil && got.Name() != tt.want {
			t.Errorf("NormalizeRepoTag(%q) = %s, want %s", tt.raw, got.Name(), tt.want)
		}
	}
}

func TestRemapRef(t *testing.T) {
	target, err := ParseTarget("10.55.1.16:5000", "", false)
	if err != nil {
		t.Fatal(err)
	}
	prefixed, err := ParseTarget("https://10.55.1.16:5000/", "/airgap/", false)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name   string
		raw    string
		target Target
		opts   RemapOptions
		want   string
	}{
		{"short name", "nutanix/nai-api:v2.8.1", target, RemapOptions{}, "10.55.1.16:5000/nutanix/nai-api:v2.8.1"},
		{"official image", "nginx", target, RemapOptions{}, "10.55.1.16:5000/library/nginx:latest"},
		{"official image tagged", "nginx:1.25", target, RemapOptions{}, "10.55.1.16:5000/library/nginx:1.25"},
		{"official image without namespace", "nginx:1.25", target, RemapOptions{OmitLibraryNamespace: true}, "10.55.1.16:5000/nginx:1.25"},
		{"explicit library omitted", "docker.io/library/nginx:1", target, RemapOptions{OmitLibraryNamespace: true}, "10.55.1.16:5000/nginx:1"},
		{"library kept by default", "docker.io/library/nginx:1", target, RemapOptions{}, "10.55.1.16:5000/library/nginx:1"},
		{"library path of another registry kept", "quay.io/library/nginx:1", target, RemapOptions{OmitLibraryNamespace: true}, "10.55.1.16:5000/library/nginx:1"},
		{"source registry dropped", "quay.io/foo/bar:1", target, RemapOptions{}, "10.55.1.16:5000/foo/bar:1"},
		{"source registry kept", "quay.io/foo/bar:1", target, RemapOptions{KeepSourceRegistry: true}, "10.55.1.16:5000/quay.io/foo/bar:1"},
		{"source registry with port dropped", "host:5000/x/y:t", target, RemapOptions{}, "10.55.1.16:5000/x/y:t"},
		{"source registry with port kept", "host:5000/x/y:t", target, RemapOptions{KeepSourceRegistry: true}, "10.55.1.16:5000/host_5000/x/y:t"},
		{"short name never prefixed", "nutanix/nai-api:v1", target, RemapOptions{KeepSourceRegistry: true}, "10.55.1.16:5000/nutanix/nai-api:v1"},
		{"hub explicit kept", "docker.io/foo/bar:1", target, RemapOptions{KeepSourceRegistry: true}, "10.55.1.16:5000/docker.io/foo/bar:1"},
		{"prefix and scheme", "nutanix/nai-api:v2.8.1", prefixed, RemapOptions{}, "10.55.1.16:5000/airgap/nutanix/nai-api:v2.8.1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := RemapRef(tt.raw, tt.target, tt.opts)
			if err != nil {
				t.Fatalf("RemapRef: %v", err)
			}
			if got.Name() != tt.want {
				t.Errorf("RemapRef(%q) = %s, want %s", tt.raw, got.Name(), tt.want)
			}
		})
	}

	if _, err := RemapRef("nginx@sha256:"+strings.Repeat("a", 64), target, RemapOptions{}); err == nil {
		t.Error("digest reference: expected an error")
	}
}

func TestParseTargetErrors(t *testing.T) {
	for _, bad := range []string{"", "   ", "https://"} {
		if _, err := ParseTarget(bad, "", false); err == nil {
			t.Errorf("ParseTarget(%q): expected an error", bad)
		}
	}
	if _, err := ParseTarget("registry:5000", "Upper Case", false); err == nil {
		t.Error("invalid prefix: expected an error")
	}
}

func TestBuildPlan(t *testing.T) {
	target, _ := ParseTarget("reg.local:5000", "", false)
	images := []ArchiveImage{
		{Index: 0, RepoTags: []string{"a/one:1", "a/one:1", "a/two:1"}}, // repeated tag collapses
		{Index: 1, RepoTags: []string{"a/one:1"}},                       // duplicate of entry 0
		{Index: 2, RepoTags: nil},                                       // untagged
		{Index: 3, RepoTags: []string{"x/img:i-was-a-digest"}},          // digest sentinel
		{Index: 4, RepoTags: []string{"quay.io/a/three:1"}},             // clashes with nothing yet
		{Index: 5, RepoTags: []string{"docker.io/a/three:1"}},           // same destination as entry 4
	}

	plan := BuildPlan(images, target, RemapOptions{})

	if got := plan.TagCount(); got != 3 {
		t.Errorf("TagCount = %d, want 3 (a/one:1, a/two:1, a/three:1)", got)
	}
	reasons := map[int]string{}
	for _, s := range plan.Skipped {
		reasons[s.Index] = s.Reason
	}
	for _, idx := range []int{1, 2, 3, 5} {
		if reasons[idx] == "" {
			t.Errorf("entry %d should have been skipped", idx)
		}
	}
	if !strings.Contains(reasons[1], "already used by archive entry 0") {
		t.Errorf("entry 1 reason = %q", reasons[1])
	}
	if !strings.Contains(reasons[5], "keep-source-registry") {
		t.Errorf("entry 5 reason = %q", reasons[5])
	}
	if got := plan.Conflicts(); len(got) != 1 || got[0].Index != 5 {
		t.Errorf("Conflicts() = %+v, want only entry 5", got)
	}

	// With the source registry kept, nothing collides.
	plan = BuildPlan(images, target, RemapOptions{KeepSourceRegistry: true})
	if got := plan.TagCount(); got != 4 {
		t.Errorf("TagCount with KeepSourceRegistry = %d, want 4", got)
	}
}

func TestRemapImageReference(t *testing.T) {
	opts := RemapOptions{OmitLibraryNamespace: true}
	tests := []struct {
		ref, registry, want string
		wantOK              bool
	}{
		{"bitnami/nginx:1.25", "reg.local:5000", "reg.local:5000/bitnami/nginx:1.25", true},
		{"bitnami/nginx", "reg.local:5000", "reg.local:5000/bitnami/nginx", true}, // no ":latest" is invented
		{"nginx:1.25", "reg.local:5000", "reg.local:5000/nginx:1.25", true},
		{"library/nginx:1.25", "reg.local:5000", "reg.local:5000/nginx:1.25", true},
		{"docker.io/library/nginx:1.25", "reg.local:5000", "reg.local:5000/nginx:1.25", true},
		{"quay.io/acme/proxy:2.0", "reg.local:5000", "reg.local:5000/acme/proxy:2.0", true},
		{"host:5000/x/y:t", "reg.local:5000", "reg.local:5000/x/y:t", true},
		{"host:5000/x/y", "reg.local:5000", "reg.local:5000/x/y", true},
		{"acme/app@sha256:" + strings.Repeat("a", 64), "reg.local:5000", "reg.local:5000/acme/app@sha256:" + strings.Repeat("a", 64), true},
		{"bitnami/nginx:1.25", "https://harbor.test.com:5000/nai/", "harbor.test.com:5000/nai/bitnami/nginx:1.25", true},
		{"{{ .Values.image }}", "reg.local:5000", "", false},
		{"https://charts.example.com/stable", "reg.local:5000", "", false},
	}
	for _, tt := range tests {
		got, ok := RemapImageReference(tt.ref, tt.registry, opts)
		if ok != tt.wantOK || got != tt.want {
			t.Errorf("RemapImageReference(%q, %q) = (%q, %v), want (%q, %v)", tt.ref, tt.registry, got, ok, tt.want, tt.wantOK)
		}
	}
}

// A chart that was rewritten for a registry must ask for exactly the names that
// 'push' creates there. This is the property the shared naming rule guarantees.
func TestChartReferencesMatchPushedNames(t *testing.T) {
	refs := []string{
		"nginx:1.25",
		"library/nginx:1.25",
		"docker.io/library/nginx:1.25",
		"bitnami/nginx:1.25",
		"nutanix/nai-api:v2.8.1",
		"quay.io/acme/proxy:2.0",
		"ghcr.io/org/team/tool:3",
		"host:5000/x/y:t",
	}
	opts := RemapOptions{OmitLibraryNamespace: true}

	for _, registry := range []string{"10.55.1.16:5000", "harbor.test.com:5000/nai"} {
		target, err := ParseTarget(registry, "", false)
		if err != nil {
			t.Fatal(err)
		}
		for _, ref := range refs {
			chartRef, ok := RemapImageReference(ref, registry, opts)
			if !ok {
				t.Fatalf("RemapImageReference(%q) failed", ref)
			}
			pushed, err := RemapRef(ref, target, opts)
			if err != nil {
				t.Fatalf("RemapRef(%q): %v", ref, err)
			}
			if chartRef != pushed.Name() {
				t.Errorf("registry %s: chart asks for %q but push creates %q", registry, chartRef, pushed.Name())
			}
		}
	}
}

func TestPushArchiveStopsOnConflict(t *testing.T) {
	host := startRegistry(t)
	// Both images map to <host>/foo/bar:1 once the source registry is dropped.
	path := writeArchive(t, t.TempDir(), map[string]v1.Image{
		"quay.io/foo/bar:1":   mustImage(t),
		"docker.io/foo/bar:1": mustImage(t),
		"other/app:1":         mustImage(t),
	})

	var out bytes.Buffer
	res, err := PushArchive(path, host, Options{Auth: authn.Anonymous, Out: &out})
	if err == nil {
		t.Fatal("expected an error for two images with the same destination")
	}
	if !strings.Contains(err.Error(), "same destination") {
		t.Errorf("unexpected error: %v", err)
	}
	if len(res.Pushed) != 0 {
		t.Errorf("pushed %d tags; nothing should be pushed on a conflict", len(res.Pushed))
	}
	ref, _ := name.ParseReference(host + "/other/app:1")
	if _, err := remote.Head(ref, remote.WithAuth(authn.Anonymous)); err == nil {
		t.Error("an unrelated image was pushed although the plan had a conflict")
	}

	// Keeping the source registry resolves it.
	if _, err := PushArchive(path, host, Options{Auth: authn.Anonymous, Out: &out, KeepSourceRegistry: true}); err != nil {
		t.Errorf("with KeepSourceRegistry: %v", err)
	}
}

func TestPushArchive(t *testing.T) {
	host := startRegistry(t)
	path := vendorArchive(t)

	var out bytes.Buffer
	res, err := PushArchive(path, host, Options{Auth: authn.Anonymous, Out: &out})
	if err != nil {
		t.Fatalf("PushArchive: %v\n%s", err, out.String())
	}
	if len(res.Pushed) != 3 || len(res.Failed) != 0 {
		t.Fatalf("pushed %d, failed %d; want 3 and 0\n%s", len(res.Pushed), len(res.Failed), out.String())
	}

	digests := map[string]string{}
	for _, repo := range []string{
		"nutanix/nai-inference-ui:v2.8.1",
		"nutanix/nai-ui-alias:v2.8.1",
		"nutanix/nai-api:v2.8.1",
	} {
		ref, err := name.ParseReference(host + "/" + repo)
		if err != nil {
			t.Fatal(err)
		}
		desc, err := remote.Get(ref, remote.WithAuth(authn.Anonymous))
		if err != nil {
			t.Fatalf("%s is not in the registry: %v", ref, err)
		}
		digests[repo] = desc.Digest.String()

		img, err := desc.Image()
		if err != nil {
			t.Fatal(err)
		}
		layers, err := img.Layers()
		if err != nil || len(layers) != 2 {
			t.Errorf("%s: got %d layers (err %v), want 2", ref, len(layers), err)
		}
	}

	if digests["nutanix/nai-inference-ui:v2.8.1"] != digests["nutanix/nai-ui-alias:v2.8.1"] {
		t.Error("two tags of the same image should resolve to the same digest")
	}
	if digests["nutanix/nai-inference-ui:v2.8.1"] == digests["nutanix/nai-api:v2.8.1"] {
		t.Error("different images should have different digests")
	}
}

func TestPushArchiveTargetPrefixAndSourceRegistry(t *testing.T) {
	host := startRegistry(t)
	path := writeArchive(t, t.TempDir(), map[string]v1.Image{
		"quay.io/foo/bar:1": mustImage(t),
		"nginx:1.25":        mustImage(t),
	})

	var out bytes.Buffer
	_, err := PushArchive(path, host, Options{
		Auth:               authn.Anonymous,
		Out:                &out,
		TargetPrefix:       "airgap",
		KeepSourceRegistry: true,
	})
	if err != nil {
		t.Fatalf("PushArchive: %v\n%s", err, out.String())
	}

	for _, want := range []string{
		host + "/airgap/quay.io/foo/bar:1",
		host + "/airgap/library/nginx:1.25",
	} {
		ref, err := name.ParseReference(want)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := remote.Head(ref, remote.WithAuth(authn.Anonymous)); err != nil {
			t.Errorf("expected %s in the registry: %v", want, err)
		}
	}
}

func TestPushArchiveDryRun(t *testing.T) {
	path := vendorArchive(t)

	var out bytes.Buffer
	// The target does not exist; a dry run must not try to reach it.
	res, err := PushArchive(path, "registry.invalid:5000", Options{DryRun: true, Out: &out})
	if err != nil {
		t.Fatalf("PushArchive dry run: %v", err)
	}
	if !res.DryRun || len(res.Pushed) != 0 || len(res.Failed) != 0 {
		t.Errorf("dry run result = %+v", res)
	}
	if res.Plan.TagCount() != 3 {
		t.Errorf("plan has %d tags, want 3", res.Plan.TagCount())
	}
	for _, want := range []string{
		"nutanix/nai-api:v2.8.1 -> registry.invalid:5000/nutanix/nai-api:v2.8.1",
		"nutanix/nai-inference-ui:v2.8.1 -> registry.invalid:5000/nutanix/nai-inference-ui:v2.8.1",
		"Dry run: nothing was pushed",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output is missing %q:\n%s", want, out.String())
		}
	}
}

func TestPushArchiveReportsFailures(t *testing.T) {
	srv := httptest.NewServer(registry.New())
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close() // nothing is listening any more

	var out bytes.Buffer
	res, err := PushArchive(vendorArchive(t), host, Options{Auth: authn.Anonymous, Out: &out})
	if err == nil {
		t.Fatal("expected an error when the registry is unreachable")
	}
	if len(res.Failed) != 3 || len(res.Pushed) != 0 {
		t.Errorf("failed %d, pushed %d; want 3 and 0", len(res.Failed), len(res.Pushed))
	}

	// Each failure is reported once, on Out. The returned error only counts them.
	if got := strings.Count(out.String(), "FAILED"); got != 3 {
		t.Errorf("FAILED lines = %d, want 3\n%s", got, out.String())
	}
	if !strings.Contains(err.Error(), "3 of 3 tag(s) failed") {
		t.Errorf("error = %q, want the failure count", err)
	}
	if strings.Contains(err.Error(), "connect") {
		t.Errorf("error repeats the per-image message: %q", err)
	}
}

func TestPushArchiveAs(t *testing.T) {
	host := startRegistry(t)
	path := writeArchive(t, t.TempDir(), map[string]v1.Image{"app:1": mustImage(t)})

	if err := PushArchiveAs(path, host+"/team/app:1.0", Options{Auth: authn.Anonymous}); err != nil {
		t.Fatalf("PushArchiveAs: %v", err)
	}
	ref, _ := name.ParseReference(host + "/team/app:1.0")
	if _, err := remote.Head(ref, remote.WithAuth(authn.Anonymous)); err != nil {
		t.Errorf("image not found after push: %v", err)
	}
}

func TestPushArchiveNotAnArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.tar")
	if err := os.WriteFile(path, []byte("not a tar"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PushArchive(path, "reg.local:5000", Options{Out: &bytes.Buffer{}}); err == nil {
		t.Error("expected an error for a file that is not a Docker archive")
	}
}

// gzipFile writes a gzip-compressed copy of src and returns its path.
func gzipFile(t *testing.T, src string) string {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "vendor.tar.gz")
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	if _, err := gw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return dst
}

func TestGzipArchive(t *testing.T) {
	gz := gzipFile(t, vendorArchive(t))

	if ok, err := IsDockerArchive(gz); err != nil || !ok {
		t.Fatalf("IsDockerArchive(gzip) = (%v, %v), want (true, nil)", ok, err)
	}

	host := startRegistry(t)
	var out bytes.Buffer
	res, err := PushArchive(gz, host, Options{Auth: authn.Anonymous, Out: &out})
	if err != nil {
		t.Fatalf("PushArchive(gzip): %v\n%s", err, out.String())
	}
	if len(res.Pushed) != 3 {
		t.Errorf("pushed %d tags, want 3", len(res.Pushed))
	}
	if !strings.Contains(out.String(), "Decompressing") {
		t.Errorf("expected a decompression message:\n%s", out.String())
	}

	// The temporary decompressed copy must be gone again.
	leftovers, _ := filepath.Glob(filepath.Join(os.TempDir(), "capsailer-docker-archive-*.tar"))
	if len(leftovers) != 0 {
		t.Errorf("temporary files left behind: %v", leftovers)
	}
}

func TestIsDockerArchiveIgnoresCapsailerBundle(t *testing.T) {
	// A Capsailer bundle holds images/ and charts/; it is not a docker save archive,
	// even though images/*.tar inside it are.
	path := filepath.Join(t.TempDir(), "bundle.tar.gz")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for _, e := range []struct{ name, body string }{
		{"charts/nginx-1.0.0.tgz", "chart"},
		{"images/nginx_1.25.tar", "image"},
		{"manifest.yaml", "images: []"},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o644, Size: int64(len(e.body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	_ = gw.Close()
	_ = f.Close()

	if ok, err := IsDockerArchive(path); err != nil || ok {
		t.Errorf("IsDockerArchive(bundle) = (%v, %v), want (false, nil)", ok, err)
	}
}

func TestParseTargetPlainHTTP(t *testing.T) {
	https, err := ParseTarget("harbor.test.com:5000", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if got := https.Registry.Scheme(); got != "https" {
		t.Errorf("default scheme = %s, want https", got)
	}

	plain, err := ParseTarget("harbor.test.com:5000", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if got := plain.Registry.Scheme(); got != "http" {
		t.Errorf("plain HTTP scheme = %s, want http", got)
	}

	tag, err := RemapRef("nutanix/nai-api:v1", plain, RemapOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := tag.Scheme(); got != "http" {
		t.Errorf("remapped tag scheme = %s, want http (the setting must carry over)", got)
	}
}

func TestPushArchiveParallel(t *testing.T) {
	host := startRegistry(t)
	tags := map[string]v1.Image{}
	for _, n := range []string{"a", "b", "c", "d", "e", "f"} {
		tags["team/app-"+n+":1"] = mustImage(t)
	}
	path := writeArchive(t, t.TempDir(), tags)

	var out bytes.Buffer
	res, err := PushArchive(path, host, Options{Auth: authn.Anonymous, Out: &out, Jobs: 4})
	if err != nil {
		t.Fatalf("PushArchive: %v\n%s", err, out.String())
	}
	if len(res.Pushed) != 6 || len(res.Failed) != 0 {
		t.Errorf("pushed %d, failed %d; want 6 and 0", len(res.Pushed), len(res.Failed))
	}
	for raw := range tags {
		ref, _ := name.ParseReference(host + "/" + raw)
		if _, err := remote.Head(ref, remote.WithAuth(authn.Anonymous)); err != nil {
			t.Errorf("%s missing after parallel push: %v", raw, err)
		}
	}
}

func TestExpectedReference(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	plain, err := ParseTarget("reg.local:5000", "", false)
	if err != nil {
		t.Fatal(err)
	}
	prefixed, err := ParseTarget("reg.local:5000", "airgap", false)
	if err != nil {
		t.Fatal(err)
	}
	omit := RemapOptions{OmitLibraryNamespace: true}

	tests := []struct {
		name   string
		raw    string
		target Target
		opts   RemapOptions
		want   string
	}{
		{"short name", "nutanix/nai-api:v2", plain, omit, "reg.local:5000/nutanix/nai-api:v2"},
		{"official image drops library", "nginx:1.25", plain, omit, "reg.local:5000/nginx:1.25"},
		{"official image keeps library for archives", "nginx:1.25", plain, RemapOptions{}, "reg.local:5000/library/nginx:1.25"},
		{"no tag means latest", "nginx", plain, omit, "reg.local:5000/nginx:latest"},
		{"source registry dropped", "quay.io/acme/proxy:2.0", plain, omit, "reg.local:5000/acme/proxy:2.0"},
		{"source registry kept", "quay.io/acme/proxy:2.0", plain, RemapOptions{KeepSourceRegistry: true}, "reg.local:5000/quay.io/acme/proxy:2.0"},
		{"prefix", "nginx:1.25", prefixed, omit, "reg.local:5000/airgap/nginx:1.25"},
		{"digest", "quay.io/acme/proxy@" + digest, plain, omit, "reg.local:5000/acme/proxy@" + digest},
		{"already on the target", "reg.local:5000/acme/proxy:2.0", plain, omit, "reg.local:5000/acme/proxy:2.0"},
		{"already on the target with prefix", "reg.local:5000/airgap/proxy:2.0", prefixed, omit, "reg.local:5000/airgap/proxy:2.0"},
		{"on the target but outside the prefix gets the prefix", "reg.local:5000/proxy:2.0", prefixed, omit, "reg.local:5000/airgap/proxy:2.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ExpectedReference(tt.raw, tt.target, tt.opts)
			if err != nil {
				t.Fatalf("ExpectedReference: %v", err)
			}
			if got.Name() != tt.want {
				t.Errorf("got %s, want %s", got.Name(), tt.want)
			}
		})
	}

	if _, err := ExpectedReference("Not A Ref", plain, omit); err == nil {
		t.Error("expected an error for an invalid reference")
	}
}
