package dockerarchive

import (
	"fmt"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
)

// repositoryChars mirrors the characters go-containerregistry accepts in a
// repository path.
const repositoryChars = "abcdefghijklmnopqrstuvwxyz0123456789_-./"

// Target describes where images are pushed: a registry plus an optional path
// prefix that is prepended to every repository.
type Target struct {
	Registry name.Registry
	// Path is the optional repository prefix without leading or trailing
	// slashes, for example "airgap/vendor".
	Path string
}

// ParseTarget builds a Target from a registry (host[:port], optionally with a
// scheme or a path, for example "https://10.55.1.16:5000/airgap") and an
// additional path prefix. With plainHTTP the registry is contacted over HTTP
// instead of HTTPS; without it, HTTP is only used for localhost, private
// network addresses and *.local names.
func ParseTarget(registry, prefix string, plainHTTP bool) (Target, error) {
	registry = TrimRegistryURL(registry)
	if registry == "" {
		return Target{}, fmt.Errorf("target registry must not be empty")
	}

	host, path := registry, ""
	if i := strings.Index(registry, "/"); i >= 0 {
		host, path = registry[:i], registry[i+1:]
	}

	var regOpts []name.Option
	if plainHTTP {
		regOpts = append(regOpts, name.Insecure)
	}
	reg, err := name.NewRegistry(host, regOpts...)
	if err != nil {
		return Target{}, fmt.Errorf("invalid target registry %q: %w", host, err)
	}

	full := strings.Trim(strings.Join([]string{path, strings.Trim(prefix, "/")}, "/"), "/")
	full = strings.ReplaceAll(full, "//", "/")
	if full != "" {
		if err := checkRepositoryPath(full); err != nil {
			return Target{}, fmt.Errorf("invalid target path %q: %w", full, err)
		}
	}
	return Target{Registry: reg, Path: full}, nil
}

// RemapOptions tunes how source references are mapped to the target.
type RemapOptions struct {
	// KeepSourceRegistry keeps an explicit source registry as the first path
	// element, so quay.io/foo/bar becomes <target>/quay.io/foo/bar. By default
	// the source registry is dropped. Short names such as nutanix/nai-api have
	// no explicit registry and are never prefixed.
	KeepSourceRegistry bool
	// OmitLibraryNamespace maps Docker Hub official images without the
	// "library/" namespace: "nginx" and "library/nginx" both become "nginx"
	// instead of "library/nginx". Capsailer bundles and the chart rewriting
	// done by 'capsailer build' use this, so pushed names and chart values agree.
	OmitLibraryNamespace bool
}

// RemapRef rewrites a raw RepoTag to a fully qualified tag on target.
//
//	nutanix/nai-api:v2.8.1  -> <target>/nutanix/nai-api:v2.8.1
//	nginx                   -> <target>/library/nginx:latest
//	quay.io/foo/bar:1       -> <target>/foo/bar:1  (or <target>/quay.io/foo/bar:1)
//	host:5000/x/y:t         -> <target>/x/y:t      (or <target>/host_5000/x/y:t)
func RemapRef(raw string, target Target, opts RemapOptions) (name.Tag, error) {
	src, err := NormalizeRepoTag(raw)
	if err != nil {
		return name.Tag{}, err
	}
	return remapTag(raw, src, target, opts)
}

func remapTag(raw string, src name.Tag, target Target, opts RemapOptions) (name.Tag, error) {
	repo := repositoryPath(raw, src.Repository, opts)

	if target.Path != "" {
		repo = target.Path + "/" + repo
	}
	if err := checkRepositoryPath(repo); err != nil {
		return name.Tag{}, fmt.Errorf("cannot map %q: %w", raw, err)
	}

	return target.Registry.Repo(repo).Tag(src.TagStr()), nil
}

// repositoryPath is the single naming rule shared by pushing images and by
// rewriting image references in Helm charts, so both always agree. It returns
// the repository path below the target registry for a source repository:
//
//   - the source registry is dropped (quay.io/foo/bar -> foo/bar), unless
//     KeepSourceRegistry is set and the source named one explicitly
//   - the implicit "library/" namespace of Docker Hub is not added or kept when
//     OmitLibraryNamespace is set (nginx and library/nginx -> nginx)
func repositoryPath(raw string, src name.Repository, opts RemapOptions) string {
	repo := src.RepositoryStr()

	if opts.OmitLibraryNamespace && src.RegistryStr() == name.DefaultRegistry {
		repo = strings.TrimPrefix(repo, "library/")
	}

	if opts.KeepSourceRegistry && hasExplicitRegistry(raw) {
		host := src.RegistryStr()
		if host == name.DefaultRegistry {
			host = "docker.io"
		}
		// A port separator is not valid in a repository path.
		repo = strings.ReplaceAll(host, ":", "_") + "/" + repo
	}
	return repo
}

// TrimRegistryURL removes a scheme and trailing slashes from a registry URL
// ("https://harbor.test.com:5000/nai/" becomes "harbor.test.com:5000/nai").
func TrimRegistryURL(registry string) string {
	registry = strings.TrimSpace(registry)
	registry = strings.TrimPrefix(registry, "https://")
	registry = strings.TrimPrefix(registry, "http://")
	return strings.Trim(registry, "/")
}

// RepositoryPath returns the repository path an image reference gets below the
// target registry, without registry host or tag. ok is false if ref is not a
// valid image reference (for example an unrendered template expression).
func RepositoryPath(ref string, opts RemapOptions) (path string, ok bool) {
	parsed, err := name.ParseReference(strings.TrimSpace(ref))
	if err != nil {
		return "", false
	}
	return repositoryPath(ref, parsed.Context(), opts), true
}

// RemapImageReference rewrites a full image reference such as
// "bitnami/nginx:1.25" or "quay.io/acme/proxy@sha256:..." to live on registry,
// keeping the tag or digest exactly as written. It applies the same naming rule
// as PushArchive. ok is false if ref is not a valid image reference.
func RemapImageReference(ref, registry string, opts RemapOptions) (remapped string, ok bool) {
	ref = strings.TrimSpace(ref)
	parsed, err := name.ParseReference(ref)
	if err != nil {
		return "", false
	}

	suffix := ""
	switch r := parsed.(type) {
	case name.Digest:
		suffix = "@" + r.DigestStr()
	case name.Tag:
		// Only keep a tag that was written in the reference; do not add ":latest".
		last := ref[strings.LastIndex(ref, "/")+1:]
		if strings.Contains(last, ":") {
			suffix = ":" + r.TagStr()
		}
	}

	return TrimRegistryURL(registry) + "/" + repositoryPath(ref, parsed.Context(), opts) + suffix, true
}

// ExpectedReference returns the reference that raw has on target after a push:
// the name an image from a bundle, or an image a chart asks for, must have in
// the registry. A tag or digest is kept as written; without either, ":latest"
// is assumed, which is what a cluster pulls.
//
// A reference that already points at the target registry (a chart rewritten by
// 'capsailer build --rewrite-image-references') is used as it is.
func ExpectedReference(raw string, target Target, opts RemapOptions) (name.Reference, error) {
	raw = strings.TrimSpace(raw)
	parsed, err := name.ParseReference(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid image reference %q: %w", raw, err)
	}

	repo := parsed.Context().RepositoryStr()
	onTarget := parsed.Context().RegistryStr() == target.Registry.RegistryStr() &&
		(target.Path == "" || strings.HasPrefix(repo, target.Path+"/"))
	if !onTarget {
		repo = repositoryPath(raw, parsed.Context(), opts)
		if target.Path != "" {
			repo = target.Path + "/" + repo
		}
		if err := checkRepositoryPath(repo); err != nil {
			return nil, fmt.Errorf("cannot map %q: %w", raw, err)
		}
	}

	dest := target.Registry.Repo(repo)
	if d, ok := parsed.(name.Digest); ok {
		return dest.Digest(d.DigestStr()), nil
	}
	return dest.Tag(parsed.Identifier()), nil
}

// hasExplicitRegistry applies the same rule as go-containerregistry: the first
// path element is a registry only if it contains a '.' or a ':'.
func hasExplicitRegistry(raw string) bool {
	parts := strings.SplitN(raw, "/", 2)
	return len(parts) == 2 && strings.ContainsAny(parts[0], ".:")
}

func checkRepositoryPath(p string) error {
	if p == "" {
		return fmt.Errorf("repository path is empty")
	}
	if strings.HasPrefix(p, "/") || strings.HasSuffix(p, "/") || strings.Contains(p, "//") {
		return fmt.Errorf("repository path %q has an empty element", p)
	}
	for _, r := range p {
		if !strings.ContainsRune(repositoryChars, r) {
			return fmt.Errorf("repository path %q contains invalid character %q (must be lowercase)", p, r)
		}
	}
	return nil
}
