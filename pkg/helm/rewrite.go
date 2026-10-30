package helm

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/capsailer/capsailer-cli/pkg/dockerarchive"
	"github.com/capsailer/capsailer-cli/pkg/utils"
	"gopkg.in/yaml.v3"
)

// RewriteImageReferences rewrites image references in a chart to use a private registry
func RewriteImageReferences(chartPath, registryURL string) error {
	// Create a temporary directory to extract the chart
	tempDir, err := os.MkdirTemp("", "chart-extract-")
	if err != nil {
		return fmt.Errorf("failed to create temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tempDir) }()

	// Extract the chart to the temp directory
	if err := utils.NewUnpacker(utils.UnpackOptions{
		BundlePath: chartPath,
		OutputDir:  tempDir,
		Quiet:      true,
	}).Unpack(); err != nil {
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

	// Create the new archive next to the original so the final rename stays on
	// one filesystem.
	outputTempFile, err := os.CreateTemp(filepath.Dir(chartPath), ".chart-*.tgz")
	if err != nil {
		return fmt.Errorf("failed to create temp file: %w", err)
	}
	outputPath := outputTempFile.Name()
	if err := outputTempFile.Close(); err != nil {
		_ = os.Remove(outputPath)
		return fmt.Errorf("failed to close temp file: %w", err)
	}

	if err := packChart(chartDir, dirs[0].Name(), outputPath); err != nil {
		_ = os.Remove(outputPath)
		return fmt.Errorf("failed to create chart archive: %w", err)
	}

	// Replace the original chart
	if err := os.Rename(outputPath, chartPath); err != nil {
		_ = os.Remove(outputPath)
		return fmt.Errorf("failed to replace original chart: %w", err)
	}

	return nil
}

// packChart writes the chart directory dir to a .tgz at outputPath, with every
// entry below the top-level directory rootName as Helm expects.
func packChart(dir, rootName, outputPath string) (err error) {
	out, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := out.Close(); closeErr != nil && err == nil {
			err = closeErr
		}
	}()

	gw := gzip.NewWriter(out)
	tw := tar.NewWriter(gw)

	walkErr := filepath.Walk(dir, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		// Charts hold regular files and directories only.
		if !info.Mode().IsRegular() && !info.IsDir() {
			return nil
		}

		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		name := rootName
		if rel != "." {
			name = rootName + "/" + filepath.ToSlash(rel)
		}

		header, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		header.Name = name
		if info.IsDir() {
			header.Name += "/"
		}
		if err := tw.WriteHeader(header); err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}

		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(tw, f)
		return err
	})
	if walkErr != nil {
		return walkErr
	}
	if err := tw.Close(); err != nil {
		return err
	}
	return gw.Close()
}

// imageNaming is the naming rule shared with 'capsailer push', so the images a
// bundle pushes are found under the names the rewritten charts ask for.
var imageNaming = dockerarchive.RemapOptions{OmitLibraryNamespace: true}

// rewriteImageReferencesInValues rewrites image references in values map.
//
// Each reference moves to registryURL and keeps its repository path and tag:
//
//	bitnami/nginx:1.25        -> <registry>/bitnami/nginx:1.25
//	quay.io/acme/proxy:2.0    -> <registry>/acme/proxy:2.0
//	nginx:1.25                -> <registry>/nginx:1.25
//
// Values that are not valid image references, such as template expressions or
// chart repository URLs, are left unchanged.
func rewriteImageReferencesInValues(data map[string]interface{}, registryURL string) {
	registry := dockerarchive.TrimRegistryURL(registryURL)

	// Charts such as Bitnami's split an image into registry and repository fields
	// and join them as <registry>/<repository>:<tag>.
	if registryField, hasRegistry := data["registry"].(string); hasRegistry {
		if repository, hasRepo := data["repository"].(string); hasRepo && repository != "" {
			if registryField == registry {
				return // already rewritten
			}

			ref := repository
			if registryField != "" {
				ref = registryField + "/" + repository
			}
			if path, ok := dockerarchive.RepositoryPath(ref, imageNaming); ok {
				data["registry"] = registry
				data["repository"] = path
				return
			}
		}
	}

	// Check for standalone repository fields
	for _, field := range []string{"repository", "image"} {
		repoStr, isStr := data[field].(string)
		if !isStr || repoStr == "" {
			continue
		}
		// Don't rewrite if it's already using our registry
		if strings.HasPrefix(repoStr, registry+"/") {
			continue
		}
		if remapped, ok := dockerarchive.RemapImageReference(repoStr, registry, imageNaming); ok {
			data[field] = remapped
		}
	}

	// Recursively check nested maps
	for _, value := range data {
		if nestedMap, ok := value.(map[string]interface{}); ok {
			rewriteImageReferencesInValues(nestedMap, registryURL)
		}
	}
}
