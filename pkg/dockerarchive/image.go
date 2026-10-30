package dockerarchive

import (
	"context"
	"fmt"
	"os"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/daemon"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// ImageLoader returns the image behind a reference, for example from the local
// Docker daemon.
type ImageLoader func(ctx context.Context, ref name.Reference) (v1.Image, error)

// DaemonLoader reads images from the local Docker daemon through its API, so
// the docker command line client is not needed.
func DaemonLoader(ctx context.Context, ref name.Reference) (v1.Image, error) {
	img, err := daemon.Image(ref, daemon.WithContext(ctx))
	if err != nil {
		return nil, fmt.Errorf("image %s not found in the local Docker daemon: %w", ref.Name(), err)
	}
	return img, nil
}

// PushDaemonImage pushes an image from the local Docker daemon to target. The
// destination follows the same naming rule as bundle pushes: the source
// registry is dropped and the full repository path is kept.
func PushDaemonImage(raw, target string, opts Options) (Mapping, error) {
	return PushImage(raw, target, DaemonLoader, opts)
}

// PushImage loads raw with load and pushes it to target under the name given
// by the shared naming rule. It returns the source and destination.
func PushImage(raw, target string, load ImageLoader, opts Options) (Mapping, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}

	tgt, err := ParseTarget(target, opts.TargetPrefix, opts.PlainHTTP)
	if err != nil {
		return Mapping{}, err
	}
	dest, err := RemapRef(raw, tgt, RemapOptions{
		KeepSourceRegistry:   opts.KeepSourceRegistry,
		OmitLibraryNamespace: true,
	})
	if err != nil {
		return Mapping{}, fmt.Errorf("cannot push %q: %w", raw, err)
	}
	src, err := name.ParseReference(raw)
	if err != nil {
		return Mapping{}, fmt.Errorf("invalid image reference %q: %w", raw, err)
	}
	m := Mapping{Source: raw, Dest: dest}

	remoteOpts, err := remoteOptions(ctx, opts)
	if err != nil {
		return m, err
	}
	img, err := load(ctx, src)
	if err != nil {
		return m, err
	}

	lw := newLiveWriter(out)
	progress := newPushProgress(lw, 1)
	defer progress.close()
	err = progress.push(raw, dest.Name(), func(updates chan<- v1.Update) error {
		return remote.Write(dest, img, append(remoteOpts[:len(remoteOpts):len(remoteOpts)], remote.WithProgress(updates))...)
	})
	if err != nil {
		return m, fmt.Errorf("pushing %s: %w", dest.Name(), err)
	}
	return m, nil
}
