package helm

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// RewriteImageReferences rewrites image references in a chart to use a private registry
func RewriteImageReferences(chartPath, registryURL string) error {
	// Create a temporary directory to extract the chart
	tempDir, err := os.MkdirTemp("", "chart-extract-")
	if err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}
	defer os.RemoveAll(tempDir)

	// Extract the chart to the temp directory
	if err := os.MkdirAll(tempDir, 0755); err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}

	// Extract the chart using tar command
	cmd := exec.Command("tar", "-xzf", chartPath, "-C", tempDir)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to extract chart: %w", err)
	}

	// Find the chart directory (should be only one directory)
	dirs, err := os.ReadDir(tempDir)
	if err != nil {
		return fmt.Errorf("failed to read temp directory: %w", err)
	}

	if len(dirs) == 0 {
		return fmt.Errorf("no chart found in the archive")
	}

	chartDir := filepath.Join(tempDir, dirs[0].Name())

	// Read and modify the values.yaml file
	valuesPath := filepath.Join(chartDir, "values.yaml")
	valuesData, err := os.ReadFile(valuesPath)
	if err != nil {
		return fmt.Errorf("failed to read values.yaml: %w", err)
	}

	// Parse values.yaml
	var values map[string]interface{}
	if err := yaml.Unmarshal(valuesData, &values); err != nil {
		return fmt.Errorf("failed to parse values.yaml: %w", err)
	}

	// Rewrite image references
	rewriteImageReferencesInValues(values, registryURL)

	// Convert back to YAML
	newValuesData, err := yaml.Marshal(values)
	if err != nil {
		return fmt.Errorf("failed to marshal values.yaml: %w", err)
	}

	// Write the modified values.yaml
	if err := os.WriteFile(valuesPath, newValuesData, 0644); err != nil {
		return fmt.Errorf("failed to write values.yaml: %w", err)
	}

	// Create a new chart archive
	outputTempFile, err := os.CreateTemp("", "chart-*.tgz")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	outputTempFile.Close()
	outputPath := outputTempFile.Name()

	// Create the archive using tar command
	cmd = exec.Command("tar", "-czf", outputPath, "-C", tempDir, dirs[0].Name())
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("failed to create chart archive: %w", err)
	}

	// Replace the original chart
	if err := os.Rename(outputPath, chartPath); err != nil {
		return fmt.Errorf("failed to replace original chart: %w", err)
	}

	return nil
}

// rewriteImageReferencesInValues rewrites image references in values map
func rewriteImageReferencesInValues(data map[string]interface{}, registryURL string) {
	// Check if this is an image configuration section with registry and repository fields
	if _, hasRegistry := data["registry"].(string); hasRegistry {
		if repository, hasRepo := data["repository"].(string); hasRepo && repository != "" {
			// We found both registry and repository fields
			// Update the registry field to our private registry
			data["registry"] = registryURL

			// If the repository includes a path (e.g., bitnami/nginx), keep only the image name
			if strings.Contains(repository, "/") {
				parts := strings.Split(repository, "/")
				data["repository"] = parts[len(parts)-1]
			}

			return
		}
	}

	// Check for standalone repository fields
	repoFields := []string{"repository", "image"}
	for _, field := range repoFields {
		if repo, ok := data[field]; ok {
			if repoStr, isStr := repo.(string); isStr && repoStr != "" {
				// Don't rewrite if it's already using our registry
				if !strings.HasPrefix(repoStr, registryURL) {
					// Extract the image name without registry
					parts := strings.Split(repoStr, "/")
					imageName := parts[len(parts)-1]

					// Rewrite to use our registry
					data[field] = fmt.Sprintf("%s/%s", registryURL, imageName)
				}
			}
		}
	}

	// Recursively check nested maps
	for _, value := range data {
		if nestedMap, ok := value.(map[string]interface{}); ok {
			rewriteImageReferencesInValues(nestedMap, registryURL)
		}
	}
}
