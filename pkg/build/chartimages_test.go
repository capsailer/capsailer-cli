package build

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/capsailer/capsailer-cli/pkg/utils"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
)

// writeTestChart packs a chart whose deployment uses nginx, a pinned-by-digest
// image and an image taken from the values file.
func writeTestChart(t *testing.T, dir string) {
	t.Helper()
	c := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: "v2", Name: "web", Version: "1.0.0"},
		Values:   map[string]interface{}{"sidecar": "busybox:1.36"},
		Raw:      []*chart.File{{Name: "values.yaml", Data: []byte("sidecar: busybox:1.36\n")}},
		Templates: []*chart.File{{
			Name: "templates/deployment.yaml",
			Data: []byte(`apiVersion: apps/v1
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
        - name: pinned
          image: ghcr.io/acme/pinned@sha256:` + strings.Repeat("a", 64) + `
`),
		}},
	}
	if _, err := chartutil.Save(c, dir); err != nil {
		t.Fatal(err)
	}
}

func TestParseChartImagesMode(t *testing.T) {
	for in, want := range map[string]ChartImagesMode{
		"": ChartImagesWarn, "warn": ChartImagesWarn, " ADD ": ChartImagesAdd,
		"error": ChartImagesError, "off": ChartImagesOff,
	} {
		got, err := ParseChartImagesMode(in)
		if err != nil || got != want {
			t.Errorf("ParseChartImagesMode(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := ParseChartImagesMode("sometimes"); err == nil {
		t.Error("expected an error for an unknown mode")
	}
}

func TestCheckChartImages(t *testing.T) {
	chartsDir := t.TempDir()
	writeTestChart(t, chartsDir)

	manifest := &utils.Manifest{
		// docker.io/library/nginx:1.25 is the same image as nginx:1.25.
		Images: []string{"docker.io/library/nginx:1.25"},
		Charts: []utils.Chart{{Name: "web", Version: "1.0.0"}},
	}
	b := NewBuilder(BuildOptions{})

	t.Run("warn lists the missing images and adds nothing", func(t *testing.T) {
		extra, err := b.checkChartImages(manifest, chartsDir, ChartImagesWarn)
		if err != nil || len(extra) != 0 {
			t.Errorf("got %v, %v; want nothing added and no error", extra, err)
		}
	})

	t.Run("add returns tagged images and skips digests", func(t *testing.T) {
		extra, err := b.checkChartImages(manifest, chartsDir, ChartImagesAdd)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"busybox:1.36"}; !reflect.DeepEqual(extra, want) {
			t.Errorf("extra = %v, want %v", extra, want)
		}
	})

	t.Run("error fails and names every missing image", func(t *testing.T) {
		_, err := b.checkChartImages(manifest, chartsDir, ChartImagesError)
		if err == nil {
			t.Fatal("expected an error")
		}
		for _, want := range []string{"2 image(s)", "busybox:1.36", "ghcr.io/acme/pinned@sha256:", "web 1.0.0"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q does not mention %q", err, want)
			}
		}
	})

	t.Run("a complete manifest passes in every mode", func(t *testing.T) {
		full := &utils.Manifest{
			Images: []string{"nginx:1.25", "busybox:1.36", "ghcr.io/acme/pinned@sha256:" + strings.Repeat("a", 64)},
			Charts: manifest.Charts,
		}
		for _, mode := range []ChartImagesMode{ChartImagesWarn, ChartImagesAdd, ChartImagesError} {
			extra, err := b.checkChartImages(full, chartsDir, mode)
			if err != nil || len(extra) != 0 {
				t.Errorf("mode %s: got %v, %v; want nothing missing", mode, extra, err)
			}
		}
	})

	t.Run("the values file from the manifest is used", func(t *testing.T) {
		values := filepath.Join(t.TempDir(), "values.yaml")
		if err := os.WriteFile(values, []byte("sidecar: redis:7.2\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		m := &utils.Manifest{
			Images: []string{"nginx:1.25"},
			Charts: []utils.Chart{{Name: "web", Version: "1.0.0", ValuesFile: values}},
		}
		extra, err := b.checkChartImages(m, chartsDir, ChartImagesAdd)
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"redis:7.2"}; !reflect.DeepEqual(extra, want) {
			t.Errorf("extra = %v, want %v", extra, want)
		}
	})

	t.Run("an unreadable chart fails only in error mode", func(t *testing.T) {
		m := &utils.Manifest{Images: []string{"nginx"}, Charts: []utils.Chart{{Name: "gone", Version: "9.9.9"}}}
		if _, err := b.checkChartImages(m, chartsDir, ChartImagesWarn); err != nil {
			t.Errorf("warn mode: unexpected error %v", err)
		}
		if _, err := b.checkChartImages(m, chartsDir, ChartImagesError); err == nil {
			t.Error("error mode: expected an error")
		}
	})
}

func TestBuildRejectsInvalidChartImagesMode(t *testing.T) {
	err := NewBuilder(BuildOptions{ManifestPath: "does-not-exist.yaml", ChartImages: "sometimes"}).Build()
	if err == nil || !strings.Contains(err.Error(), "--chart-images") {
		t.Errorf("err = %v, want a --chart-images error", err)
	}
}

func TestChartSource(t *testing.T) {
	env := func(vars map[string]string) func(string) string {
		return func(k string) string { return vars[k] }
	}
	// An isolated, empty Helm configuration keeps the test independent of the machine.
	t.Setenv("HELM_REPOSITORY_CONFIG", filepath.Join(t.TempDir(), "repositories.yaml"))

	t.Run("the password comes from the environment", func(t *testing.T) {
		src, err := chartSource(utils.Chart{
			Name: "web", Version: "1.0.0", Repo: " oci://registry.example.com/charts ",
			Username: "robot", PasswordEnv: "CHART_PASSWORD", CAFile: "ca.pem", InsecureSkipTLSVerify: true,
		}, env(map[string]string{"CHART_PASSWORD": "s3cret"}))
		if err != nil {
			t.Fatal(err)
		}
		if src.Username != "robot" || src.Password != "s3cret" || src.Repo != "oci://registry.example.com/charts" ||
			src.CAFile != "ca.pem" || !src.InsecureSkipTLSVerify || !src.IsOCI() {
			t.Errorf("source = %+v", src)
		}
	})

	t.Run("a missing variable is an error that names it but not the chart's secret", func(t *testing.T) {
		_, err := chartSource(utils.Chart{Name: "web", Repo: "https://charts.example.com", Username: "robot", PasswordEnv: "CHART_PASSWORD"}, env(nil))
		if err == nil || !strings.Contains(err.Error(), "CHART_PASSWORD") {
			t.Errorf("err = %v, want one that names CHART_PASSWORD", err)
		}
	})

	t.Run("anonymous by default", func(t *testing.T) {
		src, err := chartSource(utils.Chart{Name: "web", Version: "1.0.0", Repo: "https://charts.example.com"}, env(nil))
		if err != nil || src.Username != "" || src.Password != "" {
			t.Errorf("source = %+v, err = %v", src, err)
		}
	})
}
