package utils

import (
	"errors"
	"fmt"
	"os"
	"strings"

	yaml "gopkg.in/yaml.v3"
)

// LoadManifest loads and validates a manifest from a file
func LoadManifest(filePath string) (*Manifest, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to read manifest file: %w", err)
	}

	manifest := &Manifest{}
	if err := yaml.Unmarshal(data, manifest); err != nil {
		return nil, fmt.Errorf("failed to parse manifest YAML: %w", err)
	}

	if err := validateManifest(manifest); err != nil {
		return nil, err
	}

	return manifest, nil
}

// validateManifest ensures the manifest contains valid entries
func validateManifest(manifest *Manifest) error {
	if len(manifest.Images) == 0 && len(manifest.Charts) == 0 {
		return errors.New("manifest must contain at least one image or chart")
	}

	// Validate images
	for i, image := range manifest.Images {
		if strings.TrimSpace(image) == "" {
			return fmt.Errorf("image at index %d is empty", i)
		}
		// TODO: More advanced image validation could be added here
	}

	// Validate charts
	for i, chart := range manifest.Charts {
		if strings.TrimSpace(chart.Name) == "" {
			return fmt.Errorf("chart at index %d has no name", i)
		}
		if strings.TrimSpace(chart.Repo) == "" {
			return fmt.Errorf("chart at index %d has no repository", i)
		}
		if strings.TrimSpace(chart.Version) == "" {
			return fmt.Errorf("chart at index %d has no version", i)
		}
		repo := strings.ToLower(strings.TrimSpace(chart.Repo))
		if !strings.HasPrefix(repo, "http://") && !strings.HasPrefix(repo, "https://") && !strings.HasPrefix(repo, "oci://") {
			return fmt.Errorf("chart '%s' has repository '%s': it must start with https://, http:// or oci://", chart.Name, chart.Repo)
		}
		if (chart.Username == "") != (chart.PasswordEnv == "") {
			return fmt.Errorf("chart '%s': username and passwordEnv must be set together", chart.Name)
		}
		if chart.CAFile != "" {
			if _, err := os.Stat(chart.CAFile); os.IsNotExist(err) {
				return fmt.Errorf("caFile '%s' for chart '%s' does not exist", chart.CAFile, chart.Name)
			}
		}
		if chart.ValuesFile != "" {
			if _, err := os.Stat(chart.ValuesFile); os.IsNotExist(err) {
				return fmt.Errorf("values file '%s' for chart '%s' does not exist", chart.ValuesFile, chart.Name)
			}
		}
	}

	return nil
}
