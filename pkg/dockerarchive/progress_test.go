package dockerarchive

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

func TestHumanBytes(t *testing.T) {
	tests := map[int64]string{
		0:              "0 B",
		999:            "999 B",
		1000:           "1.0 kB",
		1500:           "1.5 kB",
		4_500_000:      "4.5 MB",
		12_800_000_000: "12.8 GB",
	}
	for in, want := range tests {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestBar(t *testing.T) {
	if got := bar(0, 4, 8); got != "[░░░░░░░░]" {
		t.Errorf("bar(0,4) = %s", got)
	}
	if got := bar(2, 4, 8); got != "[████░░░░]" {
		t.Errorf("bar(2,4) = %s", got)
	}
	if got := bar(9, 4, 8); got != "[████████]" {
		t.Errorf("bar over 100%% = %s", got)
	}
	if got := bar(0, 0, 4); got != "[░░░░]" {
		t.Errorf("bar with no total = %s", got)
	}
}

func TestTruncate(t *testing.T) {
	if got := truncate("abcdef", 4); got != "abc…" {
		t.Errorf("truncate = %q", got)
	}
	if got := truncate("abc", 4); got != "abc" {
		t.Errorf("short string changed: %q", got)
	}
	if got := truncate("ääää", 3); got != "ää…" {
		t.Errorf("multi-byte truncate = %q", got)
	}
}

// A plain writer (not a terminal) must get plain lines and never escape codes.
func TestLiveWriterPlain(t *testing.T) {
	var buf bytes.Buffer
	lw := newLiveWriter(&buf)
	if lw.live {
		t.Fatal("a buffer must not be treated as a terminal")
	}
	lw.setStatus("status")
	_, _ = lw.Write([]byte("hello\n"))
	lw.clearStatus()
	if got := buf.String(); got != "hello\n" {
		t.Errorf("output = %q, want only the line", got)
	}
}

// On a terminal, log lines scroll above a status line that is erased before
// each write and drawn again after it.
func TestLiveWriterTerminal(t *testing.T) {
	var buf bytes.Buffer
	lw := &liveWriter{w: &buf, live: true, width: 40}

	lw.setStatus("working")
	_, _ = lw.Write([]byte("line one\n"))
	lw.clearStatus()

	want := "\rworking" + "\r\033[K" + "line one\n" + "\rworking" + "\r\033[K"
	if got := buf.String(); got != want {
		t.Errorf("output = %q\nwant     %q", got, want)
	}
}

func TestPushProgressCountsBytesAndLines(t *testing.T) {
	var buf bytes.Buffer
	lw := newLiveWriter(&buf)
	p := newPushProgress(lw, 2)

	err := p.push("team/app:1", "reg/team/app:1", func(ch chan<- v1.Update) error {
		ch <- v1.Update{Total: 1000, Complete: 400}
		ch <- v1.Update{Total: 1000, Complete: 1000}
		close(ch)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// The registry client does not always close the channel (it does not when
	// it fails early); push must not hang on that.
	boom := errors.New("boom")
	err = p.push("team/db:2", "reg/team/db:2", func(ch chan<- v1.Update) error {
		ch <- v1.Update{Total: 500, Complete: 100}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want boom", err)
	}
	p.close()
	p.close() // closing twice is harmless

	out := buf.String()
	for _, want := range []string{
		"[1/2] Pushing team/app:1 -> reg/team/app:1",
		"[1/2] Pushed team/app:1 (1.0 kB,",
		"[2/2] Pushing team/db:2 -> reg/team/db:2",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Pushed team/db:2") {
		t.Errorf("a failed push must not be reported as pushed:\n%s", out)
	}
	if p.bytes != 1100 {
		t.Errorf("bytes = %d, want 1100", p.bytes)
	}
	if p.finished != 2 || p.failed != 1 {
		t.Errorf("finished %d failed %d, want 2 and 1", p.finished, p.failed)
	}
}

func TestStatusLine(t *testing.T) {
	p := &pushProgress{
		total:    41,
		start:    time.Now().Add(-10 * time.Second),
		finished: 12,
		failed:   1,
		bytes:    4_200_000_000,
		active: map[int]*activePush{
			13: {label: "nutanix/nai-vllm:v0.26.0-gpu", update: v1.Update{Total: 1000, Complete: 270}},
			14: {label: "nutanix/nai-api:v2", update: v1.Update{Total: 100, Complete: 5}},
			15: {label: "nutanix/third:1"},
		},
	}
	got := p.statusLine()
	for _, want := range []string{"12/41", "(1 failed)", "4.2 GB", "/s", "now: nai-vllm:v0.26.0-gpu 27%", "nai-api:v2 5%", "+1 more"} {
		if !strings.Contains(got, want) {
			t.Errorf("status line lacks %q: %s", want, got)
		}
	}
}

func TestHeartbeatsOnlyForMovingPushes(t *testing.T) {
	p := &pushProgress{
		total:    3,
		lastBeat: time.Now().Add(-time.Minute),
		active: map[int]*activePush{
			1: {label: "a:1", update: v1.Update{Total: 1000, Complete: 500}},
			2: {label: "b:1", update: v1.Update{Total: 1000, Complete: 0}, beatDone: 0},
		},
	}
	lines := p.heartbeats(time.Now())
	if len(lines) != 1 || !strings.Contains(lines[0], "a:1: 500 B / 1.0 kB (50%)") {
		t.Fatalf("heartbeats = %q", lines)
	}
	// Nothing changed and the interval has not elapsed again.
	if again := p.heartbeats(time.Now()); len(again) != 0 {
		t.Errorf("repeated heartbeat: %q", again)
	}
}

// slowBody delays every read, so uploads take long enough for progress
// updates to be sent while other pushes are running.
type slowBody struct {
	io.ReadCloser
}

func (s slowBody) Read(p []byte) (int, error) {
	time.Sleep(time.Millisecond)
	if len(p) > 16<<10 {
		p = p[:16<<10]
	}
	return s.ReadCloser.Read(p)
}

type slowTransport struct{ next http.RoundTripper }

func (s slowTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil && (r.Method == http.MethodPatch || r.Method == http.MethodPut) {
		r.Body = slowBody{r.Body}
	}
	return s.next.RoundTrip(r)
}

// Parallel, slow uploads must finish, report every image once and count the
// bytes that moved.
func TestPushArchiveParallelProgress(t *testing.T) {
	host := startRegistry(t)
	tags := map[string]v1.Image{}
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		tags["team/app-"+n+":1"] = mustImage(t)
	}
	path := writeArchive(t, t.TempDir(), tags)

	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		_, err := PushArchive(path, host, Options{
			Auth:      authn.Anonymous,
			Out:       &out,
			Jobs:      3,
			Transport: slowTransport{http.DefaultTransport},
		})
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("PushArchive: %v\n%s", err, out.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatal("push did not finish")
	}

	text := out.String()
	for _, n := range []string{"a", "b", "c", "d", "e"} {
		if got := strings.Count(text, "Pushed team/app-"+n+":1 ("); got != 1 {
			t.Errorf("app-%s reported %d times, want once\n%s", n, got, text)
		}
	}
	if !strings.Contains(text, "Pushed 5 tag(s), 0 failed in ") {
		t.Errorf("summary missing:\n%s", text)
	}
	if strings.Contains(text, "\033") {
		t.Errorf("plain output must not contain escape codes: %q", text)
	}
}
