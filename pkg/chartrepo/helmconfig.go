package chartrepo

import (
	"os"
	"strings"

	"github.com/docker/cli/cli/config/configfile"
	"github.com/google/go-containerregistry/pkg/authn"
	"helm.sh/helm/v3/pkg/helmpath"
	"helm.sh/helm/v3/pkg/repo"
)

// helmRepositoriesFile is the file 'helm repo add' writes to.
func helmRepositoriesFile() string {
	if p := os.Getenv("HELM_REPOSITORY_CONFIG"); p != "" {
		return p
	}
	return helmpath.ConfigPath("repositories.yaml")
}

// helmRegistryConfigFile is the file 'helm registry login' writes to.
func helmRegistryConfigFile() string {
	if p := os.Getenv("HELM_REGISTRY_CONFIG"); p != "" {
		return p
	}
	return helmpath.ConfigPath("registry/config.json")
}

// WithHelmRepository fills in the credentials and TLS settings of src from the
// repository that was added with 'helm repo add' under the same URL. Settings
// already present in src win. It returns true when a matching repository was
// found and contributed something.
func WithHelmRepository(src Source) (Source, bool) {
	return withHelmRepository(src, helmRepositoriesFile())
}

func withHelmRepository(src Source, path string) (Source, bool) {
	if src.IsOCI() || src.Username != "" {
		return src, false
	}
	file, err := repo.LoadFile(path)
	if err != nil {
		return src, false
	}
	want := strings.TrimRight(src.Repo, "/")
	for _, e := range file.Repositories {
		if strings.TrimRight(e.URL, "/") != want {
			continue
		}
		used := false
		fill := func(dst *string, v string) {
			if *dst == "" && v != "" {
				*dst, used = v, true
			}
		}
		fill(&src.Username, e.Username)
		fill(&src.Password, e.Password)
		fill(&src.CAFile, e.CAFile)
		fill(&src.CertFile, e.CertFile)
		fill(&src.KeyFile, e.KeyFile)
		if e.InsecureSkipTLSverify && !src.InsecureSkipTLSVerify {
			src.InsecureSkipTLSVerify, used = true, true
		}
		if e.PassCredentialsAll && !src.PassCredentialsAll {
			src.PassCredentialsAll, used = true, true
		}
		return src, used
	}
	return src, false
}

// helmRegistryKeychain reads the credentials 'helm registry login' stores. They
// are kept apart from Docker's, so the default keychain does not see them.
type helmRegistryKeychain struct{}

func (helmRegistryKeychain) Resolve(target authn.Resource) (authn.Authenticator, error) {
	f, err := os.Open(helmRegistryConfigFile())
	if err != nil {
		return authn.Anonymous, nil
	}
	defer func() { _ = f.Close() }()

	cf := configfile.New(f.Name())
	if err := cf.LoadFromReader(f); err != nil {
		return authn.Anonymous, nil
	}
	cfg, err := cf.GetAuthConfig(target.RegistryStr())
	if err != nil || (cfg.Username == "" && cfg.Auth == "" && cfg.IdentityToken == "" && cfg.RegistryToken == "") {
		return authn.Anonymous, nil
	}
	return authn.FromConfig(authn.AuthConfig{
		Username:      cfg.Username,
		Password:      cfg.Password,
		Auth:          cfg.Auth,
		IdentityToken: cfg.IdentityToken,
		RegistryToken: cfg.RegistryToken,
	}), nil
}
