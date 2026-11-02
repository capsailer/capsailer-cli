// Package chartrepo downloads Helm charts from classic HTTP(S) chart
// repositories and from OCI registries, with or without credentials.
package chartrepo

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"helm.sh/helm/v3/pkg/getter"
	"helm.sh/helm/v3/pkg/repo"
)

// chartLayerMediaType is the media type of the layer that holds the chart
// archive in an OCI artifact made by 'helm push'.
const chartLayerMediaType = "application/vnd.cncf.helm.chart.content.v1.tar+gzip"

// Source says where one chart comes from and how to reach it.
type Source struct {
	// Name and Version identify the chart.
	Name    string
	Version string
	// Repo is an http(s):// chart repository or an oci:// registry path. For
	// OCI the chart name is appended: oci://registry.example.com/charts and
	// the name "web" is the artifact registry.example.com/charts/web.
	Repo string

	// Username and Password are sent as HTTP basic authentication. When
	// Username is empty, OCI registries fall back to the credentials from
	// 'docker login' and 'helm registry login'.
	Username string
	Password string

	// CAFile is a PEM file with the certificate authority that signed the
	// server's certificate. CertFile and KeyFile are a client certificate.
	CAFile   string
	CertFile string
	KeyFile  string
	// InsecureSkipTLSVerify disables certificate verification.
	InsecureSkipTLSVerify bool
	// PassCredentialsAll also sends the credentials to other hosts that the
	// repository's index points to. By default they only go to the repository's
	// own host.
	PassCredentialsAll bool
}

// IsOCI reports whether the chart is stored in an OCI registry.
func (s Source) IsOCI() bool { return strings.HasPrefix(strings.ToLower(s.Repo), "oci://") }

// Fetch downloads the chart archive (.tgz).
func Fetch(ctx context.Context, src Source) ([]byte, error) {
	var (
		data []byte
		err  error
	)
	switch {
	case src.IsOCI():
		data, err = fetchOCI(ctx, src)
	case strings.HasPrefix(strings.ToLower(src.Repo), "http://"), strings.HasPrefix(strings.ToLower(src.Repo), "https://"):
		data, err = fetchHTTP(src)
	default:
		return nil, fmt.Errorf("unsupported chart repository %q: use an http(s):// repository or an oci:// registry", src.Repo)
	}
	if err != nil {
		return nil, addHint(err, src)
	}
	return data, nil
}

// addHint explains authentication failures, which registries and repositories
// report with little detail.
func addHint(err error, src Source) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "401") || strings.Contains(strings.ToUpper(msg), "UNAUTHORIZED"):
		if src.Username == "" {
			return fmt.Errorf("%w\n  the repository asks for a login: set username and passwordEnv for this chart in the manifest%s", err, loginHint(src))
		}
		return fmt.Errorf("%w\n  the repository rejected the credentials of user %q: check the user and the password in the environment variable", err, src.Username)
	case strings.Contains(msg, "403") || strings.Contains(strings.ToUpper(msg), "DENIED") || strings.Contains(strings.ToUpper(msg), "FORBIDDEN"):
		if src.Username == "" {
			return fmt.Errorf("%w\n  access was refused: the chart may be private; set username and passwordEnv for it in the manifest%s", err, loginHint(src))
		}
		return fmt.Errorf("%w\n  access was refused: check that user %q may read this chart", err, src.Username)
	case strings.Contains(msg, "x509:"):
		return fmt.Errorf("%w\n  the certificate is not trusted: set caFile for this chart in the manifest, or add the CA to the system trust store", err)
	}
	return err
}

func loginHint(src Source) string {
	if src.IsOCI() {
		return ", or log in with 'docker login' or 'helm registry login'"
	}
	return ", or add the repository with 'helm repo add --username ...'"
}

// ---- OCI -------------------------------------------------------------------

func fetchOCI(ctx context.Context, src Source) ([]byte, error) {
	base := strings.Trim(src.Repo[len("oci://"):], "/")
	if base == "" {
		return nil, fmt.Errorf("oci repository %q has no registry", src.Repo)
	}
	// Tags cannot hold '+', so Helm stores 1.0.0+build as 1.0.0_build.
	ref, err := name.NewTag(base + "/" + src.Name + ":" + strings.ReplaceAll(src.Version, "+", "_"))
	if err != nil {
		return nil, fmt.Errorf("invalid chart reference for %s %s in %s: %w", src.Name, src.Version, src.Repo, err)
	}

	opts, err := ociOptions(ctx, src)
	if err != nil {
		return nil, err
	}

	desc, err := remote.Get(ref, opts...)
	if err != nil {
		return nil, fmt.Errorf("fetching %s: %w", ref.Name(), err)
	}
	manifest, err := v1.ParseManifest(bytes.NewReader(desc.Manifest))
	if err != nil {
		return nil, fmt.Errorf("reading the manifest of %s: %w", ref.Name(), err)
	}

	var chartLayer *v1.Descriptor
	for i := range manifest.Layers {
		if string(manifest.Layers[i].MediaType) == chartLayerMediaType {
			chartLayer = &manifest.Layers[i]
			break
		}
	}
	if chartLayer == nil {
		return nil, fmt.Errorf("%s is not a Helm chart: it has no %s layer", ref.Name(), chartLayerMediaType)
	}

	layer, err := remote.Layer(ref.Context().Digest(chartLayer.Digest.String()), opts...)
	if err != nil {
		return nil, fmt.Errorf("fetching the chart layer of %s: %w", ref.Name(), err)
	}
	rc, err := layer.Compressed()
	if err != nil {
		return nil, fmt.Errorf("fetching the chart layer of %s: %w", ref.Name(), err)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(rc) // the digest is verified while reading
	if err != nil {
		return nil, fmt.Errorf("downloading %s: %w", ref.Name(), err)
	}
	return data, nil
}

func ociOptions(ctx context.Context, src Source) ([]remote.Option, error) {
	opts := []remote.Option{remote.WithContext(ctx)}
	if src.Username != "" {
		opts = append(opts, remote.WithAuth(authn.FromConfig(authn.AuthConfig{Username: src.Username, Password: src.Password})))
	} else {
		opts = append(opts, remote.WithAuthFromKeychain(authn.NewMultiKeychain(authn.DefaultKeychain, helmRegistryKeychain{})))
	}

	if src.CAFile != "" || src.CertFile != "" || src.InsecureSkipTLSVerify {
		cfg, err := tlsConfig(src)
		if err != nil {
			return nil, err
		}
		base, ok := remote.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("cannot configure TLS: unexpected default transport %T", remote.DefaultTransport)
		}
		t := base.Clone()
		t.TLSClientConfig = cfg
		opts = append(opts, remote.WithTransport(t))
	}
	return opts, nil
}

// tlsConfig builds the client TLS settings. A CA file is added to the system
// certificate authorities.
func tlsConfig(src Source) (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: src.InsecureSkipTLSVerify} //nolint:gosec // explicit user opt-in
	if src.CAFile != "" {
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		pem, err := os.ReadFile(src.CAFile)
		if err != nil {
			return nil, fmt.Errorf("reading caFile: %w", err)
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("caFile %s holds no PEM certificate", src.CAFile)
		}
		cfg.RootCAs = pool
	}
	if src.CertFile != "" || src.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(src.CertFile, src.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("loading the client certificate: %w", err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return cfg, nil
}

// ---- classic repositories --------------------------------------------------

func fetchHTTP(src Source) ([]byte, error) {
	repoURL := strings.TrimSuffix(src.Repo, "/") + "/"

	cacheDir, err := os.MkdirTemp("", "capsailer-helm-cache")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp directory for helm cache: %w", err)
	}
	defer func() { _ = os.RemoveAll(cacheDir) }()

	entry := &repo.Entry{
		Name:                  "capsailer-" + src.Name,
		URL:                   src.Repo,
		Username:              src.Username,
		Password:              src.Password,
		CAFile:                src.CAFile,
		CertFile:              src.CertFile,
		KeyFile:               src.KeyFile,
		InsecureSkipTLSverify: src.InsecureSkipTLSVerify,
		PassCredentialsAll:    src.PassCredentialsAll,
	}
	chartRepo, err := repo.NewChartRepository(entry, getter.Providers{{
		Schemes: []string{"http", "https"},
		New:     getter.NewHTTPGetter,
	}})
	if err != nil {
		return nil, err
	}
	chartRepo.CachePath = cacheDir

	indexPath, err := chartRepo.DownloadIndexFile()
	if err != nil {
		return nil, fmt.Errorf("failed to download repository index: %w", err)
	}
	indexFile, err := repo.LoadIndexFile(indexPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load repository index: %w", err)
	}

	versions, ok := indexFile.Entries[src.Name]
	if !ok {
		return nil, fmt.Errorf("chart %s not found in repository", src.Name)
	}
	var chartURL string
	for _, ver := range versions {
		if ver.Version != src.Version {
			continue
		}
		if len(ver.URLs) == 0 {
			return nil, fmt.Errorf("no download URL found for chart %s version %s", src.Name, src.Version)
		}
		chartURL = ver.URLs[0]
		break
	}
	if chartURL == "" {
		return nil, fmt.Errorf("chart version %s not found for %s", src.Version, src.Name)
	}

	// The index may use a relative URL.
	base, err := url.Parse(repoURL)
	if err != nil {
		return nil, fmt.Errorf("invalid repository URL %q: %w", src.Repo, err)
	}
	ref, err := url.Parse(chartURL)
	if err != nil {
		return nil, fmt.Errorf("invalid chart URL %q: %w", chartURL, err)
	}
	chartURL = base.ResolveReference(ref).String()

	// WithURL names the repository's own host: without PassCredentialsAll the
	// credentials are not sent anywhere else.
	opts := []getter.Option{
		getter.WithURL(src.Repo),
		getter.WithBasicAuth(src.Username, src.Password),
		getter.WithPassCredentialsAll(src.PassCredentialsAll),
		getter.WithInsecureSkipVerifyTLS(src.InsecureSkipTLSVerify),
		getter.WithTLSClientConfig(src.CertFile, src.KeyFile, src.CAFile),
	}
	g, err := getter.NewHTTPGetter(opts...)
	if err != nil {
		return nil, fmt.Errorf("failed to create the HTTP client: %w", err)
	}
	data, err := g.Get(chartURL)
	if err != nil {
		return nil, fmt.Errorf("failed to download chart: %w", err)
	}
	return data.Bytes(), nil
}

// WriteChart downloads src into dir as <name>-<version>.tgz and returns the path.
func WriteChart(ctx context.Context, src Source, dir string) (string, error) {
	data, err := Fetch(ctx, src)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, fmt.Sprintf("%s-%s.tgz", src.Name, src.Version))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", fmt.Errorf("failed to write chart file: %w", err)
	}
	return path, nil
}
