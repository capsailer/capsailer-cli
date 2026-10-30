// Package dockerarchive bridges the Docker archive format (the output of
// `docker save`) and remote OCI registries.
//
// A `docker save` tarball carries a root-level manifest.json whose RepoTags
// are usually short names such as "nutanix/nai-api:v2.8.1". Those names have no
// registry component, so libraries and tools built on go-containerregistry
// either resolve them to Docker Hub or refuse them under strict validation. In
// addition, tarball.Image refuses archives that hold more than one image.
//
// This package reads every image in the archive, rewrites each RepoTag to a
// fully qualified reference on a caller-supplied target registry, and pushes
// the result.
package dockerarchive

import (
	"archive/tar"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

const (
	// manifestName is the entry that identifies a Docker archive.
	manifestName = "manifest.json"

	// digestSentinelTag is the placeholder tag go-containerregistry writes
	// for images that were pulled by digest and therefore have no real tag.
	digestSentinelTag = "i-was-a-digest"
)

// ArchiveImage is one entry of the archive's manifest.json.
type ArchiveImage struct {
	// Index is the position of the entry in manifest.json.
	Index int
	// Config is the path of the image config file inside the archive.
	Config string
	// Layers is the number of layers listed for the image.
	Layers int
	// RepoTags are the raw tags exactly as written by `docker save`.
	RepoTags []string
}

// FileOpener returns a tarball.Opener that re-opens the file on every call.
// go-containerregistry reads the archive repeatedly (config, then each layer)
// so memory use stays flat even for multi-gigabyte archives.
func FileOpener(path string) tarball.Opener {
	return func() (io.ReadCloser, error) {
		return os.Open(path)
	}
}

// IsDockerArchive reports whether path is an uncompressed tar file with a root
// manifest.json in the `docker save` format. Capsailer's own images/*.tar files
// are in the same format and therefore also match. A gzip-compressed archive
// is not detected; decompress it first.
func IsDockerArchive(path string) (bool, error) {
	info, err := os.Stat(path)
	if err != nil {
		return false, err
	}
	if info.IsDir() {
		return false, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()

	tr := tar.NewReader(f)
	for {
		hdr, err := tr.Next()
		if err != nil {
			// io.EOF means no manifest.json; any other error means the file
			// is not a plain tar (for example gzip). Neither is an I/O error
			// worth surfacing to the caller.
			return false, nil
		}
		if hdr.Name != manifestName {
			continue
		}

		var m tarball.Manifest
		if err := json.NewDecoder(tr).Decode(&m); err != nil || len(m) == 0 {
			return false, nil
		}
		for _, d := range m {
			if d.Config == "" {
				return false, nil
			}
		}
		return true, nil
	}
}

// ListImages reads the archive's manifest.json and returns one entry per image.
func ListImages(opener tarball.Opener) ([]ArchiveImage, error) {
	m, err := tarball.LoadManifest(opener)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", manifestName, err)
	}

	images := make([]ArchiveImage, 0, len(m))
	for i, d := range m {
		images = append(images, ArchiveImage{
			Index:    i,
			Config:   d.Config,
			Layers:   len(d.Layers),
			RepoTags: d.RepoTags,
		})
	}
	return images, nil
}

// NormalizeRepoTag parses a RepoTag into a name.Tag with every implicit part
// made explicit: "nginx" becomes index.docker.io/library/nginx:latest and
// "nutanix/nai-api:v2.8.1" becomes index.docker.io/nutanix/nai-api:v2.8.1.
//
// The returned tag is also the key go-containerregistry uses to find the image
// inside the archive, so it must be passed unchanged to tarball.Image.
func NormalizeRepoTag(raw string) (name.Tag, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return name.Tag{}, fmt.Errorf("empty RepoTag")
	}
	if strings.Contains(raw, "@") {
		return name.Tag{}, fmt.Errorf("RepoTag %q contains a digest and has no tag", raw)
	}
	tag, err := name.NewTag(raw)
	if err != nil {
		return name.Tag{}, fmt.Errorf("invalid RepoTag %q: %w", raw, err)
	}
	return tag, nil
}
