package utils

import (
	"fmt"
	"os"
	"testing"
)

func TestValidateManifest(t *testing.T) {
	// Test with an empty manifest
	emptyManifest := &Manifest{}
	err := validateManifest(emptyManifest)
	if err == nil {
		t.Error("Expected error for empty manifest, but got nil")
	}

	// Test with a valid manifest
	validManifest := &Manifest{
		Images: []string{"nginx:latest"},
		Charts: []Chart{
			{
				Name:    "test-chart",
				Repo:    "https://charts.example.com",
				Version: "1.0.0",
			},
		},
	}
	err = validateManifest(validManifest)
	if err != nil {
		t.Errorf("Expected no error for valid manifest, but got: %v", err)
	}
}

func TestLoadManifest(t *testing.T) {
	// Create a temporary manifest file for testing
	manifestContent := `
images:
  - nginx:latest
  - alpine:3.19
charts:
  - name: test-chart
    repo: https://charts.example.com
    version: 1.0.0
`
	tempFile, err := os.CreateTemp("", "test-manifest-*.yaml")
	if err != nil {
		t.Fatalf("Failed to create temp file: %v", err)
	}
	defer func() {
		if err := os.Remove(tempFile.Name()); err != nil {
			fmt.Fprintf(os.Stderr, "Error removing temp file: %v\n", err)
		}
	}()

	if _, err := tempFile.Write([]byte(manifestContent)); err != nil {
		t.Fatalf("Failed to write to temp file: %v", err)
	}
	if err := tempFile.Close(); err != nil {
		t.Fatalf("Failed to close temp file: %v", err)
	}

	// Test loading the manifest
	manifest, err := LoadManifest(tempFile.Name())
	if err != nil {
		t.Fatalf("Failed to load manifest: %v", err)
	}

	// Verify the loaded manifest
	if len(manifest.Images) != 2 {
		t.Errorf("Expected 2 images, got %d", len(manifest.Images))
	}
	if len(manifest.Charts) != 1 {
		t.Errorf("Expected 1 chart, got %d", len(manifest.Charts))
	}
	if manifest.Images[0] != "nginx:latest" {
		t.Errorf("Expected first image to be nginx:latest, got %s", manifest.Images[0])
	}
	if manifest.Charts[0].Name != "test-chart" {
		t.Errorf("Expected chart name to be test-chart, got %s", manifest.Charts[0].Name)
	}
}

func TestValidateManifestChartRepositories(t *testing.T) {
	ca := t.TempDir() + "/ca.pem"
	if err := os.WriteFile(ca, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	chart := func(mod func(*Chart)) *Manifest {
		c := Chart{Name: "web", Repo: "https://charts.example.com", Version: "1.0.0"}
		mod(&c)
		return &Manifest{Charts: []Chart{c}}
	}

	valid := map[string]func(*Chart){
		"https":            func(c *Chart) {},
		"http":             func(c *Chart) { c.Repo = "http://charts.example.com" },
		"oci":              func(c *Chart) { c.Repo = "oci://registry.example.com/charts" },
		"uppercase scheme": func(c *Chart) { c.Repo = "OCI://registry.example.com/charts" },
		"login":            func(c *Chart) { c.Username, c.PasswordEnv = "robot", "PW" },
		"ca file":          func(c *Chart) { c.CAFile = ca },
	}
	for name, mod := range valid {
		if err := validateManifest(chart(mod)); err != nil {
			t.Errorf("%s: unexpected error: %v", name, err)
		}
	}

	invalid := map[string]func(*Chart){
		"no scheme":          func(c *Chart) { c.Repo = "charts.example.com" },
		"unsupported scheme": func(c *Chart) { c.Repo = "ftp://charts.example.com" },
		"username only":      func(c *Chart) { c.Username = "robot" },
		"passwordEnv only":   func(c *Chart) { c.PasswordEnv = "PW" },
		"missing ca file":    func(c *Chart) { c.CAFile = "/does/not/exist.pem" },
	}
	for name, mod := range invalid {
		if err := validateManifest(chart(mod)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
