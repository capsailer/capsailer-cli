// Package verify checks that a registry holds every image a Capsailer bundle
// needs: the images the bundle carries and the images its charts ask for.
package verify

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/capsailer/capsailer-cli/pkg/chartimages"
	"github.com/capsailer/capsailer-cli/pkg/dockerarchive"
	"github.com/capsailer/capsailer-cli/pkg/utils"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"gopkg.in/yaml.v3"
)

// Options controls Run. The naming options must match the ones used for
// 'capsailer push', otherwise the images are looked up under the wrong names.
type Options struct {
	// Registry is the registry to check, such as "harbor.example.com:5000".
	Registry string
	// TargetPrefix and KeepSourceRegistry are the same as for push.
	TargetPrefix       string
	KeepSourceRegistry bool
	// PlainHTTP contacts the registry over HTTP; SkipTLSVerify accepts any
	// certificate.
	PlainHTTP     bool
	SkipTLSVerify bool
	// Auth is used for every request. When nil, credentials come from the
	// default keychain (for example ~/.docker/config.json).
	Auth authn.Authenticator
	// Transport overrides the HTTP transport.
	Transport http.RoundTripper
	// Jobs is the number of registry requests made at the same time.
	Jobs int
	// SkipCharts checks only the images stored in the bundle.
	SkipCharts bool
	// Context is used for registry requests. Defaults to context.Background().
	Context context.Context
}

// Check is one image that must be in the registry.
type Check struct {
	// Ref is the full reference looked up in the registry.
	Ref string
	// Sources say why the image is expected, for example "bundle: nginx_1.25.tar"
	// or "chart: web-1.0.0".
	Sources []string
	// InBundle is true when the bundle carries the image itself. An image that
	// only a chart asks for may be missing from the bundle as well.
	InBundle bool
	// Found is true when the registry has the image.
	Found bool
	// Err is set when the registry could not be asked (not when the image is
	// simply absent).
	Err error
}

// Report is the outcome of Run.
type Report struct {
	// Registry is the registry that was checked.
	Registry string
	// Checks has one entry per distinct image, sorted by reference.
	Checks []Check
	// Warnings are problems that may have hidden images from the check.
	Warnings []string
}

// Missing returns the images the registry does not have.
func (r *Report) Missing() []Check {
	return r.filter(func(c Check) bool { return c.Err == nil && !c.Found })
}

// Failed returns the images that could not be checked.
func (r *Report) Failed() []Check { return r.filter(func(c Check) bool { return c.Err != nil }) }

// OK reports whether every image was found.
func (r *Report) OK() bool { return len(r.Missing()) == 0 && len(r.Failed()) == 0 }

func (r *Report) filter(keep func(Check) bool) []Check {
	var out []Check
	for _, c := range r.Checks {
		if keep(c) {
			out = append(out, c)
		}
	}
	return out
}

// Run looks up every image that bundlePath needs in the registry.
//
// bundlePath is a Capsailer bundle (.tar.gz or an unpacked directory) or a
// plain 'docker save' archive. For a bundle, the images of its images/ folder
// are checked, and so are the images its charts use, found by rendering them.
func Run(bundlePath string, opts Options) (*Report, error) {
	target, err := dockerarchive.ParseTarget(opts.Registry, opts.TargetPrefix, opts.PlainHTTP)
	if err != nil {
		return nil, err
	}
	naming := dockerarchive.RemapOptions{
		KeepSourceRegistry:   opts.KeepSourceRegistry,
		OmitLibraryNamespace: true, // the rule of 'push --bundle' and chart rewriting
	}

	if _, err := os.Stat(bundlePath); err != nil {
		return nil, fmt.Errorf("bundle not found: %s", bundlePath)
	}

	exp := newExpectations()
	report := &Report{Registry: dockerarchive.TrimRegistryURL(opts.Registry)}

	isArchive, err := dockerarchive.IsDockerArchive(bundlePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read %s: %w", bundlePath, err)
	}
	if isArchive {
		// 'push' keeps Docker Hub's library/ namespace for plain archives.
		plain := naming
		plain.OmitLibraryNamespace = false
		if err := exp.addArchive(bundlePath, "archive: ", target, plain); err != nil {
			return nil, err
		}
	} else {
		dir, cleanup, err := openBundle(bundlePath)
		if err != nil {
			return nil, err
		}
		defer cleanup()

		if err := exp.addBundleImages(dir, target, naming); err != nil {
			return nil, err
		}
		if !opts.SkipCharts {
			report.Warnings = append(report.Warnings, exp.addChartImages(dir, target, naming)...)
		}
	}

	if len(exp.order) == 0 {
		return nil, fmt.Errorf("nothing to verify: %s holds no images", bundlePath)
	}

	report.Checks = lookup(exp, opts)
	return report, nil
}

// expectations collects the images that must exist, keyed by their reference.
type expectations struct {
	order []string
	byRef map[string]*Check
	refs  map[string]name.Reference
}

func newExpectations() *expectations {
	return &expectations{byRef: map[string]*Check{}, refs: map[string]name.Reference{}}
}

func (e *expectations) add(ref name.Reference, source string, inBundle bool) {
	key := ref.Name()
	c, ok := e.byRef[key]
	if !ok {
		c = &Check{Ref: key}
		e.byRef[key] = c
		e.refs[key] = ref
		e.order = append(e.order, key)
	}
	c.InBundle = c.InBundle || inBundle
	for _, s := range c.Sources {
		if s == source {
			return
		}
	}
	c.Sources = append(c.Sources, source)
}

func (e *expectations) addArchive(path, label string, target dockerarchive.Target, naming dockerarchive.RemapOptions) error {
	plan, err := dockerarchive.PlanFile(path, target, naming)
	if err != nil {
		return err
	}
	base := filepath.Base(path)
	for _, img := range plan.Images {
		for _, m := range img.Mappings {
			e.add(m.Dest, label+base, true)
		}
	}
	return nil
}

// addBundleImages adds every tag of every tar in the bundle's images folder.
func (e *expectations) addBundleImages(dir string, target dockerarchive.Target, naming dockerarchive.RemapOptions) error {
	imagesDir := filepath.Join(dir, "images")
	if _, err := os.Stat(imagesDir); err != nil {
		// Like 'push', a directory without images/ is taken to be the images folder.
		imagesDir = dir
	}
	tars, err := filepath.Glob(filepath.Join(imagesDir, "*.tar"))
	if err != nil {
		return err
	}
	if len(tars) == 0 {
		return fmt.Errorf("no image tars found in %s", imagesDir)
	}
	sort.Strings(tars)
	for _, tar := range tars {
		if err := e.addArchive(tar, "bundle: ", target, naming); err != nil {
			return err
		}
	}
	return nil
}

// addChartImages renders every chart in the bundle and adds the images it
// uses. Problems are returned as warnings so one bad chart does not hide the
// rest.
func (e *expectations) addChartImages(dir string, target dockerarchive.Target, naming dockerarchive.RemapOptions) []string {
	chartsDir := filepath.Join(dir, "charts")
	charts, _ := filepath.Glob(filepath.Join(chartsDir, "*.tgz"))
	if len(charts) == 0 {
		return nil
	}
	sort.Strings(charts)
	valuesFor := valuesFiles(dir, chartsDir)

	var warnings []string
	for _, path := range charts {
		base := filepath.Base(path)
		label := strings.TrimSuffix(base, ".tgz")

		res, err := chartimages.Images(path, valuesFor[base])
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("cannot read the images of chart %s: %v", label, err))
			continue
		}
		warnings = append(warnings, res.Warnings...)
		for _, img := range res.Images {
			ref, err := dockerarchive.ExpectedReference(img, target, naming)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("chart %s: %v", label, err))
				continue
			}
			e.add(ref, "chart: "+label, false)
		}
	}
	return warnings
}

// valuesFiles maps a chart archive name ("web-1.0.0.tgz") to the values file
// the bundle holds for it, using the manifest stored in the bundle.
func valuesFiles(dir, chartsDir string) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(filepath.Join(dir, "manifest.yaml"))
	if err != nil {
		return out
	}
	var m utils.Manifest
	if err := yaml.Unmarshal(data, &m); err != nil {
		return out
	}
	for _, c := range m.Charts {
		if c.ValuesFile == "" {
			continue
		}
		values := filepath.Join(chartsDir, filepath.Base(c.ValuesFile))
		if _, err := os.Stat(values); err == nil {
			out[fmt.Sprintf("%s-%s.tgz", c.Name, c.Version)] = values
		}
	}
	return out
}

// lookup asks the registry for every expected image.
func lookup(e *expectations, opts Options) []Check {
	jobs := opts.Jobs
	if jobs < 1 {
		jobs = 4
	}
	archiveOpts := dockerarchive.Options{
		SkipTLSVerify: opts.SkipTLSVerify,
		PlainHTTP:     opts.PlainHTTP,
		Auth:          opts.Auth,
		Transport:     opts.Transport,
		Context:       opts.Context,
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, jobs)
	for _, key := range e.order {
		c := e.byRef[key]
		ref := e.refs[key]
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			c.Found, c.Err = dockerarchive.Exists(ref, archiveOpts)
		}()
	}
	wg.Wait()

	checks := make([]Check, 0, len(e.order))
	for _, key := range e.order {
		checks = append(checks, *e.byRef[key])
	}
	sort.Slice(checks, func(i, j int) bool { return checks[i].Ref < checks[j].Ref })
	return checks
}

// openBundle returns the directory holding the bundle's files: the path itself
// for a directory, or a temporary directory the bundle is extracted into.
func openBundle(path string) (dir string, cleanup func(), err error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", func() {}, err
	}
	if info.IsDir() {
		return path, func() {}, nil
	}

	tmp, err := os.MkdirTemp("", "capsailer-verify-")
	if err != nil {
		return "", func() {}, fmt.Errorf("failed to create temp directory: %w", err)
	}
	cleanup = func() { _ = os.RemoveAll(tmp) }
	if err := utils.NewUnpacker(utils.UnpackOptions{BundlePath: path, OutputDir: tmp, Quiet: true}).Unpack(); err != nil {
		cleanup()
		return "", func() {}, fmt.Errorf("failed to extract bundle: %w", err)
	}
	return tmp, cleanup, nil
}
