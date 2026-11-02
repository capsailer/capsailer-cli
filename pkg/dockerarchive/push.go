package dockerarchive

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// Options controls PushArchive.
type Options struct {
	// TargetPrefix is an optional repository path placed in front of every
	// pushed repository, for example "airgap".
	TargetPrefix string
	// KeepSourceRegistry keeps an explicit source registry as a path prefix.
	KeepSourceRegistry bool
	// OmitLibraryNamespace drops the implicit "library/" namespace of Docker
	// Hub official images. See RemapOptions.
	OmitLibraryNamespace bool
	// DryRun computes and prints the source -> destination mapping without
	// contacting the registry.
	DryRun bool
	// SkipTLSVerify disables TLS certificate verification. It is ignored when
	// Transport is set.
	SkipTLSVerify bool
	// PlainHTTP contacts the registry over HTTP instead of HTTPS.
	PlainHTTP bool
	// Jobs is the number of images pushed at the same time. Values below 1
	// mean one at a time.
	Jobs int
	// Auth is used for every registry request. When nil, credentials come from
	// the default keychain (for example ~/.docker/config.json), and anonymous
	// access is used if none are found.
	Auth authn.Authenticator
	// Transport overrides the HTTP transport.
	Transport http.RoundTripper
	// Context is used for registry requests. Defaults to context.Background().
	Context context.Context
	// Out receives progress output. Defaults to os.Stdout.
	Out io.Writer
}

// Mapping is one source tag and the destination it is pushed to.
type Mapping struct {
	// Source is the raw RepoTag from manifest.json.
	Source string
	// Lookup is the normalized source tag used to find the image in the archive.
	Lookup name.Tag
	// Dest is the fully qualified destination.
	Dest name.Tag
}

// PlannedImage is one archive image together with all destinations it is
// pushed to.
type PlannedImage struct {
	ArchiveImage
	Mappings []Mapping
}

// Skipped records a tag or image that is not pushed, and why.
type Skipped struct {
	Index  int
	Source string
	Reason string
	// Conflict marks a tag that would overwrite another one at the same
	// destination. It makes PushArchive fail instead of silently dropping an
	// image.
	Conflict bool
}

// Conflicts returns the skipped tags that clash with another destination.
func (p *Plan) Conflicts() []Skipped {
	var out []Skipped
	for _, s := range p.Skipped {
		if s.Conflict {
			out = append(out, s)
		}
	}
	return out
}

// Plan is the full set of pushes derived from an archive.
type Plan struct {
	Images  []PlannedImage
	Skipped []Skipped
}

// TagCount returns the number of destination tags in the plan.
func (p *Plan) TagCount() int {
	n := 0
	for _, img := range p.Images {
		n += len(img.Mappings)
	}
	return n
}

// Failure records a destination that could not be pushed.
type Failure struct {
	Mapping Mapping
	Err     error
}

// Result is the outcome of PushArchive.
type Result struct {
	Plan   *Plan
	Pushed []Mapping
	Failed []Failure
	DryRun bool
}

// BuildPlan maps every RepoTag of every image to a destination on target.
// It never contacts the registry.
func BuildPlan(images []ArchiveImage, target Target, opts RemapOptions) *Plan {
	plan := &Plan{}

	seenSource := map[string]int{}  // normalized source name -> image index
	seenDest := map[string]string{} // destination name -> raw source

	for _, img := range images {
		planned := PlannedImage{ArchiveImage: img}
		inThisImage := map[string]bool{}

		for _, raw := range img.RepoTags {
			src, err := NormalizeRepoTag(raw)
			if err != nil {
				plan.Skipped = append(plan.Skipped, Skipped{Index: img.Index, Source: raw, Reason: err.Error()})
				continue
			}
			if src.TagStr() == digestSentinelTag {
				plan.Skipped = append(plan.Skipped, Skipped{Index: img.Index, Source: raw,
					Reason: "image was pulled by digest and has no real tag"})
				continue
			}

			key := src.Name()
			if inThisImage[key] {
				continue // same tag listed twice for one image
			}
			if first, ok := seenSource[key]; ok && first != img.Index {
				plan.Skipped = append(plan.Skipped, Skipped{Index: img.Index, Source: raw,
					Reason: fmt.Sprintf("tag is already used by archive entry %d; archive lookup by tag would return that image", first)})
				continue
			}

			dest, err := remapTag(raw, src, target, opts)
			if err != nil {
				plan.Skipped = append(plan.Skipped, Skipped{Index: img.Index, Source: raw, Reason: err.Error()})
				continue
			}
			if other, ok := seenDest[dest.Name()]; ok {
				plan.Skipped = append(plan.Skipped, Skipped{Index: img.Index, Source: raw, Conflict: true,
					Reason: fmt.Sprintf("destination %s is already used by %q; use --keep-source-registry to keep them apart", dest.Name(), other)})
				continue
			}

			inThisImage[key] = true
			seenSource[key] = img.Index
			seenDest[dest.Name()] = raw
			planned.Mappings = append(planned.Mappings, Mapping{Source: raw, Lookup: src, Dest: dest})
		}

		if len(planned.Mappings) == 0 {
			if len(img.RepoTags) == 0 {
				plan.Skipped = append(plan.Skipped, Skipped{Index: img.Index,
					Reason: "image has no RepoTags, so there is no name to push it under"})
			}
			continue
		}
		plan.Images = append(plan.Images, planned)
	}

	return plan
}

// PushArchive pushes every image in the Docker archive at path to target (a
// registry such as "10.55.1.16:5000", optionally with a path). Each RepoTag is
// rewritten to a fully qualified destination on the target. Images that carry
// several tags are uploaded once per repository and tagged for each name.
//
// A failure on one image does not stop the others. Every failure is written to
// Options.Out as it happens and collected in Result.Failed; the returned error
// only counts them.
func PushArchive(path, target string, opts Options) (*Result, error) {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}

	// Output from concurrent pushes must not interleave within a line. On a
	// terminal the writer also keeps a live status line below the output.
	lw := newLiveWriter(out)
	out = lw

	tgt, err := ParseTarget(target, opts.TargetPrefix, opts.PlainHTTP)
	if err != nil {
		return nil, err
	}

	// A gzip-compressed archive is decompressed once; the rest of the function
	// works on the plain tar.
	plain, cleanup, err := plainTar(path, out)
	if err != nil {
		return nil, fmt.Errorf("%s is not a readable Docker archive: %w", path, err)
	}
	defer cleanup()

	opener := FileOpener(plain)
	images, err := ListImages(opener)
	if err != nil {
		return nil, fmt.Errorf("%s is not a readable Docker archive: %w", path, err)
	}

	plan := BuildPlan(images, tgt, RemapOptions{
		KeepSourceRegistry:   opts.KeepSourceRegistry,
		OmitLibraryNamespace: opts.OmitLibraryNamespace,
	})
	result := &Result{Plan: plan, DryRun: opts.DryRun}

	_, _ = fmt.Fprintf(out, "Archive %s contains %d image(s); %d tag(s) to push\n", path, len(images), plan.TagCount())
	for _, s := range plan.Skipped {
		if s.Source == "" {
			_, _ = fmt.Fprintf(out, "  Skipping archive entry %d: %s\n", s.Index, s.Reason)
		} else {
			_, _ = fmt.Fprintf(out, "  Skipping %s: %s\n", s.Source, s.Reason)
		}
	}
	if plan.TagCount() == 0 {
		return result, fmt.Errorf("no pushable images found in %s", path)
	}

	if opts.DryRun {
		for _, img := range plan.Images {
			for _, m := range img.Mappings {
				_, _ = fmt.Fprintf(out, "  %s -> %s\n", m.Source, m.Dest.Name())
			}
		}
		_, _ = fmt.Fprintln(out, "Dry run: nothing was pushed")
	}

	// Two different images must never end up under the same name. Stop before
	// uploading anything so no image is silently lost.
	if conflicts := plan.Conflicts(); len(conflicts) > 0 {
		return result, fmt.Errorf("%d tag(s) would overwrite another image at the same destination (first: %s); nothing was pushed", len(conflicts), conflicts[0].Reason)
	}

	if opts.DryRun {
		return result, nil
	}

	remoteOpts, err := remoteOptions(ctx, opts)
	if err != nil {
		return result, err
	}

	jobs := opts.Jobs
	if jobs < 1 {
		jobs = 1
	}

	progress := newPushProgress(lw, plan.TagCount())
	defer progress.close()

	var (
		mu  sync.Mutex // protects result
		wg  sync.WaitGroup
		sem = make(chan struct{}, jobs)
	)
	fail := func(m Mapping, err error) {
		mu.Lock()
		result.Failed = append(result.Failed, Failure{Mapping: m, Err: err})
		mu.Unlock()
		_, _ = fmt.Fprintf(out, "  FAILED %s: %v\n", m.Source, err)
	}

	for _, planned := range plan.Images {
		sem <- struct{}{}
		wg.Add(1)
		go func(planned PlannedImage) {
			defer func() { <-sem; wg.Done() }()

			// Pass the normalized original tag: it is what tarball.Image compares
			// against manifest.json, and it selects exactly this archive entry.
			img, err := loadImage(opener, planned.Mappings[0].Lookup)
			if err != nil {
				for _, m := range planned.Mappings {
					fail(m, err)
				}
				return
			}

			for _, m := range planned.Mappings {
				err := progress.push(m.Source, m.Dest.Name(), func(updates chan<- v1.Update) error {
					return remote.Write(m.Dest, img, append(remoteOpts[:len(remoteOpts):len(remoteOpts)], remote.WithProgress(updates))...)
				})
				if err != nil {
					fail(m, fmt.Errorf("pushing %s: %w", m.Dest.Name(), err))
					continue
				}
				mu.Lock()
				result.Pushed = append(result.Pushed, m)
				mu.Unlock()
			}
		}(planned)
	}
	wg.Wait()
	progress.close()

	_, _ = fmt.Fprintf(out, "Pushed %d tag(s), %d failed in %s\n", len(result.Pushed), len(result.Failed), roundDuration(progress.elapsed()))
	if len(result.Failed) > 0 {
		// Each failure was already reported on out and is in result.Failed;
		// repeating the messages here would only print them twice.
		return result, fmt.Errorf("%d of %d tag(s) failed (see the FAILED lines above)", len(result.Failed), plan.TagCount())
	}
	return result, nil
}

// PushArchiveAs pushes the single image in the archive at path to the exact
// reference dest (for example "10.55.1.16:5000/team/app:1.0"). It is meant for
// archives without usable RepoTags, where no name can be derived from the
// archive itself. Only Auth, SkipTLSVerify, PlainHTTP, Transport and Context are used.
func PushArchiveAs(path, dest string, opts Options) error {
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}

	var nameOpts []name.Option
	if opts.PlainHTTP {
		nameOpts = append(nameOpts, name.Insecure)
	}
	ref, err := name.NewTag(dest, nameOpts...)
	if err != nil {
		return fmt.Errorf("invalid destination %q: %w", dest, err)
	}
	img, err := tarball.ImageFromPath(path, nil)
	if err != nil {
		return fmt.Errorf("loading image from %s: %w", path, err)
	}
	remoteOpts, err := remoteOptions(ctx, opts)
	if err != nil {
		return err
	}
	if err := remote.Write(ref, img, remoteOpts...); err != nil {
		return fmt.Errorf("pushing %s: %w", ref.Name(), err)
	}
	return nil
}

// Exists reports whether ref (a tag or a digest) exists in its registry. A
// missing manifest is (false, nil); other failures, such as refused
// credentials or an unreachable registry, are errors.
func Exists(ref name.Reference, opts Options) (bool, error) {
	ctx := opts.Context
	if ctx == nil {
		ctx = context.Background()
	}
	remoteOpts, err := remoteOptions(ctx, opts)
	if err != nil {
		return false, err
	}
	if _, err := remote.Head(ref, remoteOpts...); err != nil {
		var terr *transport.Error
		if errors.As(err, &terr) && terr.StatusCode == http.StatusNotFound {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func remoteOptions(ctx context.Context, opts Options) ([]remote.Option, error) {
	remoteOpts := []remote.Option{remote.WithContext(ctx)}
	if opts.Auth != nil {
		remoteOpts = append(remoteOpts, remote.WithAuth(opts.Auth))
	} else {
		remoteOpts = append(remoteOpts, remote.WithAuthFromKeychain(authn.DefaultKeychain))
	}
	switch {
	case opts.Transport != nil:
		remoteOpts = append(remoteOpts, remote.WithTransport(opts.Transport))
	case opts.SkipTLSVerify:
		base, ok := remote.DefaultTransport.(*http.Transport)
		if !ok {
			return nil, fmt.Errorf("cannot configure TLS verification: unexpected default transport %T", remote.DefaultTransport)
		}
		t := base.Clone()
		t.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // explicit user opt-in
		remoteOpts = append(remoteOpts, remote.WithTransport(t))
	}
	return remoteOpts, nil
}

func loadImage(opener tarball.Opener, lookup name.Tag) (v1.Image, error) {
	i, err := tarball.Image(opener, &lookup)
	if err != nil {
		return nil, fmt.Errorf("loading %s from archive: %w", lookup.Name(), err)
	}
	return i, nil
}
