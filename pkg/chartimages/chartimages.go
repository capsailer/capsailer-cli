// Package chartimages finds the container images a Helm chart deploys by
// rendering its templates, the same way 'helm template' does.
//
// Rendering happens offline: no cluster and no registry are contacted.
package chartimages

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/google/go-containerregistry/pkg/name"
	"gopkg.in/yaml.v3"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/engine"
)

// renderKubeVersion is the Kubernetes version charts are rendered for. Charts
// choose API versions and sometimes images by it, so a current version is used
// instead of Helm's built-in default.
const renderKubeVersion = "v1.31.0"

// Result is the outcome of rendering one chart.
type Result struct {
	// Images are the image references found, as written in the rendered
	// manifests, without duplicates and sorted.
	Images []string
	// Warnings are problems that may have hidden images from the result, for
	// example a template that failed to render.
	Warnings []string
}

// Images renders the chart archive (or directory) at chartPath and returns the
// images its workloads use. valuesFile is optional; it overrides the chart's
// default values, as 'helm install -f' does.
//
// Resources that only run for 'helm test' are not included, and neither are
// ConfigMaps and Secrets. Images that are only mentioned in arguments or
// environment variables of a workload are not found.
func Images(chartPath, valuesFile string) (*Result, error) {
	chrt, err := loader.Load(chartPath)
	if err != nil {
		return nil, fmt.Errorf("loading chart %s: %w", chartPath, err)
	}

	userValues := map[string]interface{}{}
	if valuesFile != "" {
		v, err := chartutil.ReadValuesFile(valuesFile)
		if err != nil {
			return nil, fmt.Errorf("reading values file %s: %w", valuesFile, err)
		}
		userValues = v
	}

	return render(chrt, userValues)
}

// logMu serializes the temporary silencing of the standard logger. Helm's
// template engine logs every missing 'required' value there.
var logMu sync.Mutex

func render(chrt *chart.Chart, userValues map[string]interface{}) (*Result, error) {
	res := &Result{}

	// Subcharts that are listed but not packed inside the archive cannot render.
	// Checked before processing, which drops subcharts that are switched off.
	if missing := missingDependencies(chrt); len(missing) > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("chart %s: subchart(s) %s are not packed in the chart; their images cannot be found", chrt.Name(), strings.Join(missing, ", ")))
	}
	if err := chartutil.ProcessDependenciesWithMerge(chrt, userValues); err != nil {
		return nil, fmt.Errorf("processing dependencies of chart %s: %w", chrt.Name(), err)
	}

	caps := chartutil.DefaultCapabilities.Copy()
	if kv, err := chartutil.ParseKubeVersion(renderKubeVersion); err == nil {
		caps.KubeVersion = *kv
	}
	values, err := chartutil.ToRenderValues(chrt, userValues, chartutil.ReleaseOptions{
		Name:      "release-name",
		Namespace: "default",
		Revision:  1,
		IsInstall: true,
	}, caps)
	if err != nil {
		return nil, fmt.Errorf("preparing values for chart %s: %w", chrt.Name(), err)
	}

	rendered, skipped, err := renderTolerant(chrt, values)
	if err != nil {
		return nil, fmt.Errorf("rendering chart %s: %w", chrt.Name(), err)
	}
	for _, f := range skipped {
		res.Warnings = append(res.Warnings, fmt.Sprintf("chart %s: template %s could not be rendered (%s); its images cannot be found", chrt.Name(), f.template, f.reason))
	}

	found := map[string]string{} // canonical name -> reference as written
	for file, content := range rendered {
		if !isManifest(file) {
			continue
		}
		refs, err := imagesInManifest(content)
		if err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("chart %s: %s is not valid YAML after rendering (%v); its images cannot be found", chrt.Name(), file, err))
		}
		for _, ref := range refs {
			parsed, perr := name.ParseReference(ref)
			if perr != nil {
				continue
			}
			if _, dup := found[parsed.Name()]; !dup {
				found[parsed.Name()] = ref
			}
		}
	}

	for _, ref := range found {
		res.Images = append(res.Images, ref)
	}
	sort.Strings(res.Images)
	return res, nil
}

type skippedTemplate struct {
	template string
	reason   string
}

// templateInError finds the template named in a Helm rendering error such as
// "template: web/templates/job.yaml:10:52: executing ...".
var templateInError = regexp.MustCompile(`([^\s:()]+/templates/[^\s:()]+):\d+`)

// maxSkippedTemplates bounds how many failing templates are dropped.
const maxSkippedTemplates = 100

// renderTolerant renders the chart. Helm stops at the first template that
// fails, for example one that needs a value the chart does not provide. That
// would hide the images of every other template, so the failing template is
// dropped and rendering is retried. Dropped templates are returned.
func renderTolerant(chrt *chart.Chart, values chartutil.Values) (map[string]string, []skippedTemplate, error) {
	var skipped []skippedTemplate
	for {
		logMu.Lock()
		prev := log.Writer()
		log.SetOutput(io.Discard)
		// Lint mode keeps templates with missing 'required' values from failing.
		rendered, err := engine.Engine{LintMode: true}.Render(chrt, values)
		log.SetOutput(prev)
		logMu.Unlock()
		if err == nil {
			return rendered, skipped, nil
		}

		m := templateInError.FindStringSubmatch(err.Error())
		if m == nil || len(skipped) >= maxSkippedTemplates || !dropTemplate(chrt, chrt.Name(), m[1]) {
			return nil, skipped, err
		}
		skipped = append(skipped, skippedTemplate{template: m[1], reason: reasonOf(err)})
	}
}

// dropTemplate removes the template with the engine's name (for example
// "web/charts/cache/templates/sts.yaml") from the chart or one of its subcharts.
func dropTemplate(c *chart.Chart, prefix, target string) bool {
	for i, t := range c.Templates {
		if prefix+"/"+t.Name == target {
			c.Templates = append(c.Templates[:i], c.Templates[i+1:]...)
			return true
		}
	}
	for _, sub := range c.Dependencies() {
		if dropTemplate(sub, prefix+"/charts/"+sub.Name(), target) {
			return true
		}
	}
	return false
}

var reasonInError = regexp.MustCompile(`at <[^>]*>: (.*)`)

// reasonOf shortens a rendering error to its cause, for example
// "nil pointer evaluating interface {}.image".
func reasonOf(err error) string {
	msg := err.Error()
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	if m := reasonInError.FindStringSubmatch(msg); m != nil {
		return m[1]
	}
	return msg
}

// missingDependencies returns the subcharts listed in Chart.yaml that are not
// packed into the chart.
func missingDependencies(chrt *chart.Chart) []string {
	if chrt.Metadata == nil {
		return nil
	}
	packed := map[string]bool{}
	for _, d := range chrt.Dependencies() {
		packed[d.Name()] = true
	}
	var missing []string
	for _, d := range chrt.Metadata.Dependencies {
		n := d.Name
		if d.Alias != "" {
			n = d.Alias
		}
		if !packed[n] && !packed[d.Name] {
			missing = append(missing, n)
		}
	}
	return missing
}

// isManifest reports whether a rendered template is a Kubernetes manifest.
func isManifest(file string) bool {
	base := file[strings.LastIndex(file, "/")+1:]
	if strings.HasPrefix(base, "_") || strings.EqualFold(base, "NOTES.txt") {
		return false
	}
	return strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml")
}

// imagesInManifest returns the image references in a rendered, possibly
// multi-document YAML file. Documents that fail to decode end the scan; the
// references found before that are still returned together with the error.
func imagesInManifest(content string) ([]string, error) {
	var refs []string
	dec := yaml.NewDecoder(bytes.NewReader([]byte(content)))
	for {
		var doc interface{}
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return refs, nil
		}
		if err != nil {
			return refs, err
		}
		m, ok := doc.(map[string]interface{})
		if !ok || skipDocument(m) {
			continue
		}
		collectImages(doc, &refs)
	}
}

// skipDocument filters out resources whose "image" keys are not workload
// images: ConfigMaps and Secrets hold arbitrary data, and test hooks only run
// on 'helm test'.
func skipDocument(doc map[string]interface{}) bool {
	switch doc["kind"] {
	case "ConfigMap", "Secret":
		return true
	}
	meta, _ := doc["metadata"].(map[string]interface{})
	annotations, _ := meta["annotations"].(map[string]interface{})
	hook, _ := annotations["helm.sh/hook"].(string)
	for _, h := range strings.Split(hook, ",") {
		if strings.HasPrefix(strings.TrimSpace(h), "test") {
			return true
		}
	}
	return false
}

// collectImages walks any decoded YAML value and records every string stored
// under an "image" key that is a valid image reference. This covers containers,
// init containers and ephemeral containers in every kind of workload, and
// custom resources that follow the same convention.
func collectImages(v interface{}, refs *[]string) {
	switch t := v.(type) {
	case map[string]interface{}:
		for k, val := range t {
			if s, ok := val.(string); ok && k == "image" {
				if ref, ok := cleanReference(s); ok {
					*refs = append(*refs, ref)
				}
				continue
			}
			collectImages(val, refs)
		}
	case []interface{}:
		for _, val := range t {
			collectImages(val, refs)
		}
	}
}

// cleanReference returns s as an image reference, or false when it is empty,
// still contains template syntax, or is not a valid reference.
func cleanReference(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, " \t\n{}$") {
		return "", false
	}
	if _, err := name.ParseReference(s); err != nil {
		return "", false
	}
	return s, true
}
