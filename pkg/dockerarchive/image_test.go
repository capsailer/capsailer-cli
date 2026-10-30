package dockerarchive

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func TestPushImage(t *testing.T) {
	host := startRegistry(t)
	img := mustImage(t)
	var loaded string
	load := func(_ context.Context, ref name.Reference) (v1.Image, error) {
		loaded = ref.Name()
		return img, nil
	}

	tests := []struct {
		raw    string
		opts   Options
		wantAt string
	}{
		{"nutanix/nai-api:v2.8.1", Options{}, "/nutanix/nai-api:v2.8.1"},
		{"nginx:1.25", Options{}, "/nginx:1.25"},
		{"quay.io/foo/bar:1", Options{TargetPrefix: "airgap"}, "/airgap/foo/bar:1"},
	}
	for _, tt := range tests {
		t.Run(tt.raw, func(t *testing.T) {
			var out bytes.Buffer
			tt.opts.Auth = authn.Anonymous
			tt.opts.Out = &out
			m, err := PushImage(tt.raw, host, load, tt.opts)
			if err != nil {
				t.Fatalf("PushImage: %v\n%s", err, out.String())
			}
			if want := host + tt.wantAt; m.Dest.Name() != want {
				t.Errorf("dest = %s, want %s", m.Dest.Name(), want)
			}
			ref, _ := name.ParseReference(m.Dest.Name())
			want, _ := img.Digest()
			desc, err := remote.Head(ref, remote.WithAuth(authn.Anonymous))
			if err != nil {
				t.Fatalf("image missing in registry: %v", err)
			}
			if desc.Digest != want {
				t.Errorf("digest = %s, want %s", desc.Digest, want)
			}
		})
	}
	if loaded == "" {
		t.Error("loader was not called")
	}
}

func TestPushImageErrors(t *testing.T) {
	host := startRegistry(t)
	boom := func(context.Context, name.Reference) (v1.Image, error) { return nil, errors.New("boom") }

	if _, err := PushImage("nginx:1", host, boom, Options{Out: &bytes.Buffer{}}); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("loader error not returned: %v", err)
	}
	if _, err := PushImage("Not A Ref", host, boom, Options{Out: &bytes.Buffer{}}); err == nil {
		t.Error("invalid reference accepted")
	}
	if _, err := PushImage("nginx:1", "", boom, Options{Out: &bytes.Buffer{}}); err == nil {
		t.Error("empty target accepted")
	}
}
