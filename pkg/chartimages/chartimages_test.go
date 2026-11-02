package chartimages

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const deployment = `apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ .Release.Name }}-web
spec:
  template:
    spec:
      initContainers:
        - name: init
          image: "{{ .Values.init.repository }}:{{ .Values.init.tag }}"
      containers:
        - name: web
          image: "{{ .Values.image.repository }}:{{ .Values.image.tag }}"
          args: ["--sidecar=ghcr.io/not/an/image-key:1"]
        {{- if .Values.sidecar.enabled }}
        - name: sidecar
          image: {{ .Values.sidecar.image }}
        {{- end }}
`

func testChart(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "web")
	writeFiles(t, root, map[string]string{
		"Chart.yaml": "apiVersion: v2\nname: web\nversion: 1.0.0\ndependencies:\n  - name: cache\n    version: 1.0.0\n    repository: https://example.invalid\n    condition: cache.enabled\n",
		"values.yaml": `image:
  repository: nginx
  tag: "1.25"
init:
  repository: quay.io/acme/init
  tag: v1
sidecar:
  enabled: false
  image: busybox:1.36
cache:
  enabled: true
`,
		"templates/deployment.yaml": deployment,
		"templates/configmap.yaml":  "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\ndata:\n  image: ignored/configmap:1\n",
		"templates/test.yaml": `apiVersion: v1
kind: Pod
metadata:
  name: t
  annotations:
    "helm.sh/hook": test
spec:
  containers:
    - name: t
      image: test/only:1
`,
		"templates/required.yaml": `apiVersion: batch/v1
kind: Job
metadata:
  name: j
spec:
  template:
    spec:
      containers:
        - name: j
          image: {{ required "set job.image" .Values.job.image }}
`,
		"templates/_helpers.tpl":   `{{- define "x" -}}ghcr.io/helper/only:1{{- end -}}`,
		"templates/NOTES.txt":      "image: notes/ignored:1\n",
		"charts/cache/Chart.yaml":  "apiVersion: v2\nname: cache\nversion: 1.0.0\n",
		"charts/cache/values.yaml": "image: redis:7.2\n",
		"charts/cache/templates/sts.yaml": `apiVersion: apps/v1
kind: StatefulSet
metadata:
  name: cache
spec:
  template:
    spec:
      containers:
        - name: redis
          image: {{ .Values.image }}
`,
	})
	return root
}

func TestImagesFindsWorkloadImages(t *testing.T) {
	res, err := Images(testChart(t), "")
	if err != nil {
		t.Fatalf("Images: %v", err)
	}
	want := []string{"nginx:1.25", "quay.io/acme/init:v1", "redis:7.2"}
	if !reflect.DeepEqual(res.Images, want) {
		t.Errorf("images = %v, want %v", res.Images, want)
	}
	// required.yaml needs .Values.job, which the chart does not define. The
	// other templates must still be rendered.
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "required.yaml") {
		t.Errorf("warnings = %v, want one about templates/required.yaml", res.Warnings)
	}
}

func TestImagesFromPackagedChart(t *testing.T) {
	chrt, err := loader.Load(testChart(t))
	if err != nil {
		t.Fatal(err)
	}
	archive, err := chartutil.Save(chrt, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	res, err := Images(archive, "")
	if err != nil {
		t.Fatalf("Images(%s): %v", archive, err)
	}
	want := []string{"nginx:1.25", "quay.io/acme/init:v1", "redis:7.2"}
	if !reflect.DeepEqual(res.Images, want) {
		t.Errorf("images = %v, want %v", res.Images, want)
	}
}

func TestImagesHonorsValuesFile(t *testing.T) {
	chartDir := testChart(t)
	values := filepath.Join(t.TempDir(), "override.yaml")
	writeFiles(t, filepath.Dir(values), map[string]string{
		"override.yaml": "image:\n  tag: \"1.27\"\nsidecar:\n  enabled: true\ncache:\n  enabled: false\n",
	})

	res, err := Images(chartDir, values)
	if err != nil {
		t.Fatalf("Images: %v", err)
	}
	want := []string{"busybox:1.36", "nginx:1.27", "quay.io/acme/init:v1"}
	if !reflect.DeepEqual(res.Images, want) {
		t.Errorf("images = %v, want %v", res.Images, want)
	}
}

func TestImagesWarnsAboutUnpackedSubchart(t *testing.T) {
	chartDir := testChart(t)
	if err := os.RemoveAll(filepath.Join(chartDir, "charts")); err != nil {
		t.Fatal(err)
	}
	res, err := Images(chartDir, "")
	if err != nil {
		t.Fatalf("Images: %v", err)
	}
	var found bool
	for _, w := range res.Warnings {
		if strings.Contains(w, "subchart(s) cache") {
			found = true
		}
	}
	if !found {
		t.Errorf("warnings = %v, want one about the cache subchart", res.Warnings)
	}
}

func TestImagesMissingChart(t *testing.T) {
	if _, err := Images(filepath.Join(t.TempDir(), "nope.tgz"), ""); err == nil {
		t.Fatal("expected an error for a missing chart")
	}
}

func TestCleanReference(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"nginx", true},
		{"nginx:1.25", true},
		{"quay.io/acme/proxy@sha256:" + strings.Repeat("a", 64), true},
		{"", false},
		{"{{ .Values.image }}", false},
		{"$(IMAGE)", false},
		{"has space:1", false},
		{"UPPER/case:1", false},
	}
	for _, tt := range tests {
		if _, ok := cleanReference(tt.in); ok != tt.want {
			t.Errorf("cleanReference(%q) ok = %v, want %v", tt.in, ok, tt.want)
		}
	}
}
