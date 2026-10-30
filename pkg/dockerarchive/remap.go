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
// additional path prefix.
func ParseTarget(registry, prefix string) (Target, error) {
	registry = strings.TrimSpace(registry)
	registry = strings.TrimPrefix(registry, "https://")
	registry = strings.TrimPrefix(registry, "http://")
	registry = strings.Trim(registry, "/")
	if registry == "" {
		return Target{}, fmt.Errorf("target registry must not be empty")
	}

	host, path := registry, ""
	if i := strings.Index(registry, "/"); i >= 0 {
		host, path = registry[:i], registry[i+1:]
	}

	reg, err := name.NewRegistry(host)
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
	// implicit "library/" namespace ("nginx" stays "nginx" instead of
	// "library/nginx"). Capsailer bundles use this so pushed names keep
	// matching the references written by 'capsailer build'.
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
	repo := src.RepositoryStr()

	// A short name without any '/' is a Docker Hub official image whose
	// "library/" namespace was added by name parsing.
	if opts.OmitLibraryNamespace && !strings.Contains(raw, "/") {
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

	if target.Path != "" {
		repo = target.Path + "/" + repo
	}
	if err := checkRepositoryPath(repo); err != nil {
		return name.Tag{}, fmt.Errorf("cannot map %q: %w", raw, err)
	}

	return target.Registry.Repo(repo).Tag(src.TagStr()), nil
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
