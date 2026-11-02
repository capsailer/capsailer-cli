package chartrepo

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
)

const (
	user = "robot"
	pass = "s3cret"
)

// chartArchive returns a packaged chart called web at the given version.
func chartArchive(t *testing.T, version string) []byte {
	t.Helper()
	c := &chart.Chart{
		Metadata: &chart.Metadata{APIVersion: "v2", Name: "web", Version: version},
		Templates: []*chart.File{{
			Name: "templates/cm.yaml",
			Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: x\n"),
		}},
	}
	path, err := chartutil.Save(c, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func indexFor(chartURL string) string {
	return fmt.Sprintf("apiVersion: v1\ngenerated: \"2026-01-01T00:00:00Z\"\nentries:\n  web:\n    - name: web\n      version: 1.0.0\n      urls:\n        - %s\n", chartURL)
}

// repoHandler serves index.yaml and the chart, optionally behind basic auth.
func repoHandler(t *testing.T, archive []byte, chartURL string, requireAuth bool, seen *[]string) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = append(*seen, r.Header.Get("Authorization"))
		}
		if requireAuth {
			if u, p, ok := r.BasicAuth(); !ok || u != user || p != pass {
				w.Header().Set("WWW-Authenticate", `Basic realm="charts"`)
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
		}
		switch r.URL.Path {
		case "/index.yaml":
			_, _ = w.Write([]byte(indexFor(chartURL)))
		case "/web-1.0.0.tgz":
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	})
}

func TestFetchHTTPWithBasicAuth(t *testing.T) {
	archive := chartArchive(t, "1.0.0")
	srv := httptest.NewServer(repoHandler(t, archive, "web-1.0.0.tgz", true, nil))
	defer srv.Close()
	src := Source{Name: "web", Version: "1.0.0", Repo: srv.URL}

	t.Run("with the right credentials", func(t *testing.T) {
		s := src
		s.Username, s.Password = user, pass
		got, err := Fetch(context.Background(), s)
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if !bytes.Equal(got, archive) {
			t.Error("downloaded chart differs from the served one")
		}
	})

	t.Run("without credentials the error says what to do", func(t *testing.T) {
		_, err := Fetch(context.Background(), src)
		if err == nil || !strings.Contains(err.Error(), "username and passwordEnv") {
			t.Errorf("err = %v, want a hint about username and passwordEnv", err)
		}
	})

	t.Run("a wrong password is reported without leaking it", func(t *testing.T) {
		s := src
		s.Username, s.Password = user, "wrong-password"
		_, err := Fetch(context.Background(), s)
		if err == nil || !strings.Contains(err.Error(), "rejected the credentials") {
			t.Fatalf("err = %v, want a rejected-credentials hint", err)
		}
		if strings.Contains(err.Error(), "wrong-password") {
			t.Errorf("the password appears in the error: %v", err)
		}
	})
}

func TestFetchHTTPCredentialsStayOnTheRepositoryHost(t *testing.T) {
	archive := chartArchive(t, "1.0.0")

	var otherSeen []string
	other := httptest.NewServer(repoHandler(t, archive, "", false, &otherSeen))
	defer other.Close()
	repoSrv := httptest.NewServer(repoHandler(t, archive, other.URL+"/web-1.0.0.tgz", true, nil))
	defer repoSrv.Close()

	src := Source{Name: "web", Version: "1.0.0", Repo: repoSrv.URL, Username: user, Password: pass}

	if _, err := Fetch(context.Background(), src); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(otherSeen) != 1 || otherSeen[0] != "" {
		t.Errorf("credentials reached another host: Authorization = %q", otherSeen)
	}

	otherSeen = nil
	src.PassCredentialsAll = true
	if _, err := Fetch(context.Background(), src); err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if len(otherSeen) != 1 || !strings.HasPrefix(otherSeen[0], "Basic ") {
		t.Errorf("with PassCredentialsAll the other host should get them: Authorization = %q", otherSeen)
	}
}

func TestFetchHTTPSWithPrivateCA(t *testing.T) {
	archive := chartArchive(t, "1.0.0")
	srv := httptest.NewTLSServer(repoHandler(t, archive, "web-1.0.0.tgz", false, nil))
	defer srv.Close()

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(caFile, pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	src := Source{Name: "web", Version: "1.0.0", Repo: srv.URL}

	t.Run("an unknown CA is explained", func(t *testing.T) {
		_, err := Fetch(context.Background(), src)
		if err == nil || !strings.Contains(err.Error(), "caFile") {
			t.Errorf("err = %v, want a hint about caFile", err)
		}
	})
	t.Run("with caFile", func(t *testing.T) {
		s := src
		s.CAFile = caFile
		if _, err := Fetch(context.Background(), s); err != nil {
			t.Errorf("Fetch with caFile: %v", err)
		}
	})
	t.Run("with verification off", func(t *testing.T) {
		s := src
		s.InsecureSkipTLSVerify = true
		if _, err := Fetch(context.Background(), s); err != nil {
			t.Errorf("Fetch without verification: %v", err)
		}
	})
}

func TestFetchHTTPErrors(t *testing.T) {
	archive := chartArchive(t, "1.0.0")
	srv := httptest.NewServer(repoHandler(t, archive, "web-1.0.0.tgz", false, nil))
	defer srv.Close()

	if _, err := Fetch(context.Background(), Source{Name: "web", Version: "9.9.9", Repo: srv.URL}); err == nil || !strings.Contains(err.Error(), "version 9.9.9 not found") {
		t.Errorf("unknown version: err = %v", err)
	}
	if _, err := Fetch(context.Background(), Source{Name: "nope", Version: "1.0.0", Repo: srv.URL}); err == nil || !strings.Contains(err.Error(), "not found in repository") {
		t.Errorf("unknown chart: err = %v", err)
	}
	if _, err := Fetch(context.Background(), Source{Name: "web", Version: "1.0.0", Repo: "ftp://example.com"}); err == nil || !strings.Contains(err.Error(), "unsupported") {
		t.Errorf("unsupported scheme: err = %v", err)
	}
}

// ---- OCI -------------------------------------------------------------------

// authRegistry is an in-memory registry that asks for basic auth.
func authRegistry(t *testing.T) (host string) {
	t.Helper()
	inner := registry.New()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, p, ok := r.BasicAuth(); !ok || u != user || p != pass {
			w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			http.Error(w, `{"errors":[{"code":"UNAUTHORIZED"}]}`, http.StatusUnauthorized)
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return strings.TrimPrefix(srv.URL, "http://")
}

// pushChart stores a chart in the registry the way 'helm push' does.
func pushChart(t *testing.T, host, repoPath, tag string, archive []byte) {
	t.Helper()
	layer := static.NewLayer(archive, types.MediaType(chartLayerMediaType))
	img, err := mutate.Append(empty.Image, mutate.Addendum{Layer: layer})
	if err != nil {
		t.Fatal(err)
	}
	img = mutate.MediaType(img, types.OCIManifestSchema1)
	img = mutate.ConfigMediaType(img, types.MediaType("application/vnd.cncf.helm.config.v1+json"))

	ref, err := name.NewTag(host + "/" + repoPath + ":" + tag)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, img, remote.WithAuth(authn.FromConfig(authn.AuthConfig{Username: user, Password: pass}))); err != nil {
		t.Fatalf("push chart: %v", err)
	}
}

func isolateConfigs(t *testing.T) {
	t.Helper()
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	t.Setenv("HELM_REGISTRY_CONFIG", filepath.Join(t.TempDir(), "none.json"))
}

func TestFetchOCI(t *testing.T) {
	isolateConfigs(t)
	archive := chartArchive(t, "1.0.0")
	host := authRegistry(t)
	pushChart(t, host, "charts/web", "1.0.0", archive)
	pushChart(t, host, "charts/web", "1.0.0_build.5", archive) // version 1.0.0+build.5

	src := Source{Name: "web", Version: "1.0.0", Repo: "oci://" + host + "/charts", Username: user, Password: pass}

	t.Run("with credentials", func(t *testing.T) {
		got, err := Fetch(context.Background(), src)
		if err != nil {
			t.Fatalf("Fetch: %v", err)
		}
		if !bytes.Equal(got, archive) {
			t.Error("downloaded chart differs from the pushed one")
		}
	})

	t.Run("a trailing slash in the repository is fine", func(t *testing.T) {
		s := src
		s.Repo += "/"
		if _, err := Fetch(context.Background(), s); err != nil {
			t.Errorf("Fetch: %v", err)
		}
	})

	t.Run("build metadata maps to an underscore in the tag", func(t *testing.T) {
		s := src
		s.Version = "1.0.0+build.5"
		if _, err := Fetch(context.Background(), s); err != nil {
			t.Errorf("Fetch: %v", err)
		}
	})

	t.Run("without credentials", func(t *testing.T) {
		s := src
		s.Username, s.Password = "", ""
		_, err := Fetch(context.Background(), s)
		if err == nil || !strings.Contains(err.Error(), "docker login") {
			t.Errorf("err = %v, want a hint about logging in", err)
		}
	})

	t.Run("wrong credentials", func(t *testing.T) {
		s := src
		s.Password = "nope"
		_, err := Fetch(context.Background(), s)
		if err == nil || !strings.Contains(err.Error(), "rejected the credentials") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("unknown version", func(t *testing.T) {
		s := src
		s.Version = "2.0.0"
		if _, err := Fetch(context.Background(), s); err == nil {
			t.Error("expected an error")
		}
	})
}

func TestFetchOCIUsesLoginsFromDockerAndHelm(t *testing.T) {
	archive := chartArchive(t, "1.0.0")
	host := authRegistry(t)
	pushChart(t, host, "charts/web", "1.0.0", archive)
	src := Source{Name: "web", Version: "1.0.0", Repo: "oci://" + host + "/charts"}
	login := fmt.Sprintf(`{"auths":{%q:{"auth":%q}}}`, host, base64.StdEncoding.EncodeToString([]byte(user+":"+pass)))

	t.Run("docker login", func(t *testing.T) {
		isolateConfigs(t)
		dir := t.TempDir()
		t.Setenv("DOCKER_CONFIG", dir)
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(login), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Fetch(context.Background(), src); err != nil {
			t.Errorf("Fetch: %v", err)
		}
	})

	t.Run("helm registry login", func(t *testing.T) {
		isolateConfigs(t)
		file := filepath.Join(t.TempDir(), "config.json")
		t.Setenv("HELM_REGISTRY_CONFIG", file)
		if err := os.WriteFile(file, []byte(login), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Fetch(context.Background(), src); err != nil {
			t.Errorf("Fetch: %v", err)
		}
	})
}

func TestFetchOCIRejectsOtherArtifacts(t *testing.T) {
	isolateConfigs(t)
	host := authRegistry(t)
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := name.NewTag(host + "/charts/web:1.0.0")
	if err := remote.Write(ref, img, remote.WithAuth(authn.FromConfig(authn.AuthConfig{Username: user, Password: pass}))); err != nil {
		t.Fatal(err)
	}

	_, err = Fetch(context.Background(), Source{Name: "web", Version: "1.0.0", Repo: "oci://" + host + "/charts", Username: user, Password: pass})
	if err == nil || !strings.Contains(err.Error(), "not a Helm chart") {
		t.Errorf("err = %v, want 'not a Helm chart'", err)
	}
}

// ---- helm repo add ---------------------------------------------------------

func TestWithHelmRepository(t *testing.T) {
	file := filepath.Join(t.TempDir(), "repositories.yaml")
	content := `apiVersion: ""
generated: "0001-01-01T00:00:00Z"
repositories:
- name: corp
  url: https://charts.corp.example/stable
  username: alice
  password: pw
  caFile: /etc/ssl/corp.pem
  pass_credentials_all: true
- name: open
  url: https://charts.example.com
`
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	got, ok := withHelmRepository(Source{Repo: "https://charts.corp.example/stable/"}, file)
	if !ok || got.Username != "alice" || got.Password != "pw" || got.CAFile != "/etc/ssl/corp.pem" || !got.PassCredentialsAll {
		t.Errorf("got %+v, ok %v; want the corp repository's settings", got, ok)
	}

	if _, ok := withHelmRepository(Source{Repo: "https://charts.example.com"}, file); ok {
		t.Error("a repository without settings must not report a match")
	}
	if _, ok := withHelmRepository(Source{Repo: "https://other.example"}, file); ok {
		t.Error("unknown repository matched")
	}
	if got, ok := withHelmRepository(Source{Repo: "https://charts.corp.example/stable", Username: "me", CAFile: "mine.pem"}, file); ok || got.Username != "me" {
		t.Errorf("settings from the manifest must win: %+v, %v", got, ok)
	}
	if _, ok := withHelmRepository(Source{Repo: "oci://charts.corp.example/stable"}, file); ok {
		t.Error("OCI repositories are not in repositories.yaml")
	}
	if _, ok := withHelmRepository(Source{Repo: "https://charts.corp.example/stable"}, filepath.Join(t.TempDir(), "missing.yaml")); ok {
		t.Error("a missing file must not match")
	}
}
