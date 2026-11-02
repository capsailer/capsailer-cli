package verify

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/capsailer/capsailer-cli/pkg/dockerarchive"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
)

const chartTemplate = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: web
spec:
  template:
    spec:
      containers:
        - name: web
          image: nginx:1.25
        - name: side
          image: {{ .Values.sidecar }}
`

// newBundle writes an unpacked bundle with one image tar (nginx:1.25), one
// chart that uses nginx:1.25 and a sidecar, and the manifest.
func newBundle(t *testing.T, sidecar string) string {
	t.Helper()
	dir := t.TempDir()
	for _, d := range []string{"images", "charts"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	img, err := random.Image(256, 1)
	if err != nil {
		t.Fatal(err)
	}
	tag, _ := name.NewTag("nginx:1.25")
	if err := tarball.WriteToFile(filepath.Join(dir, "images", "nginx_1.25.tar"), tag, img); err != nil {
		t.Fatal(err)
	}

	c := &chart.Chart{
		Metadata:  &chart.Metadata{APIVersion: "v2", Name: "web", Version: "1.0.0"},
		Raw:       []*chart.File{{Name: "values.yaml", Data: []byte("sidecar: " + sidecar + "\n")}},
		Values:    map[string]interface{}{"sidecar": sidecar},
		Templates: []*chart.File{{Name: "templates/deployment.yaml", Data: []byte(chartTemplate)}},
	}
	if _, err := chartutil.Save(c, filepath.Join(dir, "charts")); err != nil {
		t.Fatal(err)
	}

	manifest := "images:\n  - nginx:1.25\ncharts:\n  - name: web\n    repo: https://example.invalid\n    version: 1.0.0\n"
	if err := os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func newRegistry(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(registry.New())
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

func pushBundle(t *testing.T, dir, host string) {
	t.Helper()
	res, err := dockerarchive.PushArchive(filepath.Join(dir, "images", "nginx_1.25.tar"), host, dockerarchive.Options{
		OmitLibraryNamespace: true,
		PlainHTTP:            true,
		Out:                  os.Stderr,
	})
	if err != nil {
		t.Fatalf("push: %v (%+v)", err, res)
	}
}

func refs(checks []Check) []string {
	var out []string
	for _, c := range checks {
		out = append(out, c.Ref)
	}
	return out
}

func TestRunFindsEverythingAfterAPush(t *testing.T) {
	dir := newBundle(t, "nginx:1.25")
	host := newRegistry(t)
	pushBundle(t, dir, host)

	rep, err := Run(dir, Options{Registry: host, PlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if !rep.OK() {
		t.Errorf("expected everything present: missing %v, failed %v", refs(rep.Missing()), refs(rep.Failed()))
	}
	if len(rep.Checks) != 1 || rep.Checks[0].Ref != host+"/nginx:1.25" {
		t.Errorf("checks = %v, want the single image %s/nginx:1.25", refs(rep.Checks), host)
	}
	if got := rep.Checks[0].Sources; len(got) != 2 {
		t.Errorf("sources = %v, want the image tar and the chart", got)
	}
}

func TestRunReportsMissingChartImage(t *testing.T) {
	// The chart asks for an image the bundle does not carry.
	dir := newBundle(t, "busybox:1.36")
	host := newRegistry(t)
	pushBundle(t, dir, host)

	rep, err := Run(dir, Options{Registry: host, PlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	missing := rep.Missing()
	if len(missing) != 1 || missing[0].Ref != host+"/busybox:1.36" {
		t.Fatalf("missing = %v, want %s/busybox:1.36", refs(missing), host)
	}
	if missing[0].InBundle || !strings.Contains(strings.Join(missing[0].Sources, ","), "chart: web-1.0.0") {
		t.Errorf("missing image = %+v, want a chart-only image from web-1.0.0", missing[0])
	}
	if rep.OK() {
		t.Error("OK() = true with a missing image")
	}

	// Skipping the charts checks only what the bundle carries.
	rep, err = Run(dir, Options{Registry: host, PlainHTTP: true, SkipCharts: true})
	if err != nil || !rep.OK() {
		t.Errorf("SkipCharts: err %v, missing %v", err, refs(rep.Missing()))
	}
}

func TestRunReportsImagesNeverPushed(t *testing.T) {
	dir := newBundle(t, "nginx:1.25")
	host := newRegistry(t) // nothing pushed

	rep, err := Run(dir, Options{Registry: host, PlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := refs(rep.Missing()); len(got) != 1 || got[0] != host+"/nginx:1.25" {
		t.Errorf("missing = %v", got)
	}
}

func TestRunUsesTargetPrefix(t *testing.T) {
	dir := newBundle(t, "nginx:1.25")
	host := newRegistry(t)
	if _, err := dockerarchive.PushArchive(filepath.Join(dir, "images", "nginx_1.25.tar"), host, dockerarchive.Options{
		TargetPrefix: "airgap", OmitLibraryNamespace: true, PlainHTTP: true, Out: os.Stderr,
	}); err != nil {
		t.Fatal(err)
	}

	rep, err := Run(dir, Options{Registry: host, TargetPrefix: "airgap", PlainHTTP: true})
	if err != nil || !rep.OK() {
		t.Fatalf("with the prefix: err %v, missing %v", err, refs(rep.Missing()))
	}
	rep, err = Run(dir, Options{Registry: host, PlainHTTP: true})
	if err != nil || len(rep.Missing()) != 1 {
		t.Errorf("without the prefix the image must be missing: err %v, missing %v", err, refs(rep.Missing()))
	}
}

func TestRunKeepsChartReferencesThatAlreadyPointAtTheRegistry(t *testing.T) {
	host := newRegistry(t)
	dir := newBundle(t, host+"/nginx:1.25") // as written by --rewrite-image-references
	pushBundle(t, dir, host)

	rep, err := Run(dir, Options{Registry: host, PlainHTTP: true})
	if err != nil || !rep.OK() {
		t.Fatalf("err %v, missing %v, failed %v", err, refs(rep.Missing()), refs(rep.Failed()))
	}
}

func TestRunReportsUnreachableRegistry(t *testing.T) {
	dir := newBundle(t, "nginx:1.25")
	srv := httptest.NewServer(registry.New())
	host := strings.TrimPrefix(srv.URL, "http://")
	srv.Close() // nothing listens any more

	rep, err := Run(dir, Options{Registry: host, PlainHTTP: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Failed()) != 1 || len(rep.Missing()) != 0 || rep.OK() {
		t.Errorf("failed %v, missing %v; want one failed lookup and nothing missing", refs(rep.Failed()), refs(rep.Missing()))
	}
}

func TestRunCheckImageArchive(t *testing.T) {
	dir := newBundle(t, "nginx:1.25")
	host := newRegistry(t)
	archive := filepath.Join(dir, "images", "nginx_1.25.tar")
	if _, err := dockerarchive.PushArchive(archive, host, dockerarchive.Options{PlainHTTP: true, Out: os.Stderr}); err != nil {
		t.Fatal(err)
	}

	// A plain docker save archive keeps Docker Hub's library/ namespace.
	rep, err := Run(archive, Options{Registry: host, PlainHTTP: true})
	if err != nil || !rep.OK() {
		t.Fatalf("err %v, missing %v", err, refs(rep.Missing()))
	}
}

func TestRunErrors(t *testing.T) {
	if _, err := Run(filepath.Join(t.TempDir(), "nope.tar.gz"), Options{Registry: "r.local:5000"}); err == nil {
		t.Error("expected an error for a missing bundle")
	}
	if _, err := Run(t.TempDir(), Options{Registry: "r.local:5000"}); err == nil {
		t.Error("expected an error for a bundle without images")
	}
	if _, err := Run(newBundle(t, "nginx:1.25"), Options{}); err == nil {
		t.Error("expected an error without a registry")
	}
}
