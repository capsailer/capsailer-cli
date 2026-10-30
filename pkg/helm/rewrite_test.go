package helm

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
)

const testChartYAML = "apiVersion: v2\nname: demo\nversion: 1.0.0\n"

const testValuesYAML = `image:
  registry: docker.io
  repository: bitnami/nginx
  tag: 1.25.0
sidecar:
  image: quay.io/acme/proxy:2.0
official:
  image: nginx:1.25
templated:
  image: "{{ .Values.global.image }}"
dependencies:
  repository: https://charts.example.com/stable
`

func writeChart(t *testing.T, path string) {
	t.Helper()

	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	gw := gzip.NewWriter(f)
	defer func() { _ = gw.Close() }()
	tw := tar.NewWriter(gw)
	defer func() { _ = tw.Close() }()

	files := []struct{ name, body string }{
		{"demo/Chart.yaml", testChartYAML},
		{"demo/values.yaml", testValuesYAML},
		{"demo/templates/configmap.yaml", "kind: ConfigMap\n"},
	}
	for _, file := range files {
		h := &tar.Header{Name: file.name, Mode: 0o644, Size: int64(len(file.body)), Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(file.body)); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRewriteImageReferences(t *testing.T) {
	dir := t.TempDir()
	chartPath := filepath.Join(dir, "demo-1.0.0.tgz")
	writeChart(t, chartPath)

	if err := RewriteImageReferences(chartPath, "registry.local:5000"); err != nil {
		t.Fatalf("RewriteImageReferences: %v", err)
	}

	// The result must still be a chart Helm can load, with all files kept.
	c, err := loader.LoadFile(chartPath)
	if err != nil {
		t.Fatalf("rewritten chart cannot be loaded: %v", err)
	}
	if c.Name() != "demo" || len(c.Templates) != 1 {
		t.Errorf("chart = %q with %d templates, want demo with 1", c.Name(), len(c.Templates))
	}

	image, _ := c.Values["image"].(map[string]interface{})
	if image["registry"] != "registry.local:5000" || image["repository"] != "bitnami/nginx" || image["tag"] != "1.25.0" {
		t.Errorf("image values = %v, want registry.local:5000, bitnami/nginx and tag 1.25.0", image)
	}

	checks := map[string]string{
		"sidecar":   "registry.local:5000/acme/proxy:2.0",
		"official":  "registry.local:5000/nginx:1.25",
		"templated": "{{ .Values.global.image }}", // not an image reference: untouched
	}
	for section, want := range checks {
		m, _ := c.Values[section].(map[string]interface{})
		if m["image"] != want {
			t.Errorf("%s.image = %v, want %s", section, m["image"], want)
		}
	}
	deps, _ := c.Values["dependencies"].(map[string]interface{})
	if deps["repository"] != "https://charts.example.com/stable" {
		t.Errorf("a chart repository URL was rewritten: %v", deps["repository"])
	}

	// No temporary files are left next to the chart.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("directory has %d entries after rewrite, want only the chart", len(entries))
	}
}

func TestRewriteImageReferencesInvalidChart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.tgz")
	if err := os.WriteFile(path, []byte("not a chart"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RewriteImageReferences(path, "registry.local:5000"); err == nil {
		t.Error("expected an error for an invalid chart archive")
	}
}

func TestRewriteImageReferencesIsIdempotent(t *testing.T) {
	for _, registry := range []string{"registry.local:5000", "harbor.test.com:5000/nai"} {
		dir := t.TempDir()
		chartPath := filepath.Join(dir, "demo-1.0.0.tgz")
		writeChart(t, chartPath)

		for i := 0; i < 2; i++ {
			if err := RewriteImageReferences(chartPath, registry); err != nil {
				t.Fatal(err)
			}
		}

		c, err := loader.LoadFile(chartPath)
		if err != nil {
			t.Fatal(err)
		}
		image, _ := c.Values["image"].(map[string]interface{})
		if image["registry"] != registry || image["repository"] != "bitnami/nginx" {
			t.Errorf("registry %s: after two runs image = %v", registry, image)
		}
		sidecar, _ := c.Values["sidecar"].(map[string]interface{})
		if want := registry + "/acme/proxy:2.0"; sidecar["image"] != want {
			t.Errorf("registry %s: sidecar.image = %v, want %s", registry, sidecar["image"], want)
		}
	}
}
