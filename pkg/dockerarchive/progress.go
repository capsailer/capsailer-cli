package dockerarchive

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	v1 "github.com/google/go-containerregistry/pkg/v1"
	"golang.org/x/term"
)

const (
	// statusInterval is how often the live status line is redrawn.
	statusInterval = 250 * time.Millisecond
	// heartbeatInterval is how often a plain log reports a long running push.
	heartbeatInterval = 15 * time.Second
	defaultWidth      = 80
)

// liveWriter serializes writes so lines from concurrent pushes stay intact.
// On a terminal it also keeps one status line at the bottom: the line is erased
// before every write and drawn again afterwards, so log lines scroll above it.
type liveWriter struct {
	mu     sync.Mutex
	w      io.Writer
	live   bool // w is a terminal; draw the status line
	width  int
	status string
	shown  bool
}

// newLiveWriter wraps w. The status line is only used when w is an interactive
// terminal; otherwise output stays plain lines, which suit logs and pipes.
func newLiveWriter(w io.Writer) *liveWriter {
	lw := &liveWriter{w: w, width: defaultWidth}
	if width, ok := terminalWidth(w); ok {
		lw.live = true
		lw.width = width
	}
	return lw
}

// terminalWidth reports whether w is an interactive terminal and how wide it is.
func terminalWidth(w io.Writer) (int, bool) {
	f, ok := w.(*os.File)
	if !ok || os.Getenv("TERM") == "dumb" {
		return 0, false
	}
	fd := int(f.Fd())
	if !term.IsTerminal(fd) {
		return 0, false
	}
	width, _, err := term.GetSize(fd)
	if err != nil || width < 20 {
		width = defaultWidth
	}
	return width, true
}

func (l *liveWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.eraseLocked()
	n, err := l.w.Write(p)
	l.drawLocked()
	return n, err
}

// setStatus replaces the status line. It does nothing when not on a terminal.
func (l *liveWriter) setStatus(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.status = s
	l.eraseLocked()
	l.drawLocked()
}

// clearStatus removes the status line for good.
func (l *liveWriter) clearStatus() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.status = ""
	l.eraseLocked()
}

func (l *liveWriter) eraseLocked() {
	if l.shown {
		_, _ = io.WriteString(l.w, "\r\033[K")
		l.shown = false
	}
}

func (l *liveWriter) drawLocked() {
	if !l.live || l.status == "" {
		return
	}
	_, _ = io.WriteString(l.w, "\r"+truncate(l.status, l.width-1))
	l.shown = true
}

// truncate shortens s to at most n runes, ending with an ellipsis.
func truncate(s string, n int) string {
	r := []rune(s)
	if n <= 0 || len(r) <= n {
		return s
	}
	if n == 1 {
		return string(r[:1])
	}
	return string(r[:n-1]) + "…"
}

// activePush is one registry upload in flight.
type activePush struct {
	label    string
	started  time.Time
	update   v1.Update
	beatDone int64 // Complete at the last heartbeat
}

// pushProgress reports how a set of uploads is going. It writes a line when an
// upload starts and ends, and on a terminal it also keeps a status line with an
// overall bar, the bytes processed, the speed and what is running now.
type pushProgress struct {
	out   *liveWriter
	total int
	start time.Time

	mu       sync.Mutex
	started  int
	finished int
	failed   int
	bytes    int64
	active   map[int]*activePush
	lastBeat time.Time

	stop     chan struct{}
	done     chan struct{}
	stopOnce sync.Once
}

// newPushProgress starts reporting for total uploads. Call close when done.
func newPushProgress(out *liveWriter, total int) *pushProgress {
	p := &pushProgress{
		out:      out,
		total:    total,
		start:    time.Now(),
		lastBeat: time.Now(),
		active:   map[int]*activePush{},
		stop:     make(chan struct{}),
		done:     make(chan struct{}),
	}
	go p.loop()
	return p
}

func (p *pushProgress) loop() {
	defer close(p.done)
	t := time.NewTicker(statusInterval)
	defer t.Stop()
	for {
		select {
		case <-p.stop:
			return
		case <-t.C:
			p.tick()
		}
	}
}

// tick redraws the status line, or on a plain log prints a heartbeat for
// uploads that are still moving.
func (p *pushProgress) tick() {
	if p.out.live {
		p.out.setStatus(p.statusLine())
		return
	}
	for _, line := range p.heartbeats(time.Now()) {
		_, _ = fmt.Fprintln(p.out, line)
	}
}

func (p *pushProgress) heartbeats(now time.Time) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if now.Sub(p.lastBeat) < heartbeatInterval {
		return nil
	}
	p.lastBeat = now

	var lines []string
	for _, idx := range p.activeIndexesLocked() {
		a := p.active[idx]
		if a.update.Complete == a.beatDone {
			continue // no news since the last report
		}
		a.beatDone = a.update.Complete
		lines = append(lines, fmt.Sprintf("  ... [%d/%d] %s: %s", idx, p.total, a.label, describe(a.update)))
	}
	return lines
}

func (p *pushProgress) activeIndexesLocked() []int {
	idxs := make([]int, 0, len(p.active))
	for i := range p.active {
		idxs = append(idxs, i)
	}
	sort.Ints(idxs)
	return idxs
}

// statusLine renders the live line, for example:
//
//	[████████░░░░░░░░░░░░] 12/41 · 4.2 GB · 45 MB/s · 2m10s · now: nai-vllm 27%
func (p *pushProgress) statusLine() string {
	p.mu.Lock()
	defer p.mu.Unlock()

	elapsed := time.Since(p.start)
	var b strings.Builder
	fmt.Fprintf(&b, "%s %d/%d", bar(p.finished, p.total, 20), p.finished, p.total)
	if p.failed > 0 {
		fmt.Fprintf(&b, " (%d failed)", p.failed)
	}
	fmt.Fprintf(&b, " · %s", humanBytes(p.bytes))
	if secs := elapsed.Seconds(); secs >= 2 && p.bytes > 0 {
		fmt.Fprintf(&b, " · %s/s", humanBytes(int64(float64(p.bytes)/secs)))
	}
	fmt.Fprintf(&b, " · %s", roundDuration(elapsed))

	idxs := p.activeIndexesLocked()
	for i, idx := range idxs {
		if i == 0 {
			b.WriteString(" · now: ")
		} else if i == 2 {
			fmt.Fprintf(&b, ", +%d more", len(idxs)-2)
			break
		} else {
			b.WriteString(", ")
		}
		a := p.active[idx]
		fmt.Fprintf(&b, "%s", shortName(a.label))
		if a.update.Total > 0 {
			fmt.Fprintf(&b, " %d%%", percent(a.update))
		}
	}
	return b.String()
}

// push runs one upload. write must pass the channel to remote.WithProgress; the
// registry client closes it when the upload ends. label names the upload in the
// output and detail is shown after "->".
func (p *pushProgress) push(label, dest string, write func(chan<- v1.Update) error) error {
	p.mu.Lock()
	p.started++
	idx := p.started
	a := &activePush{label: label, started: time.Now()}
	p.active[idx] = a
	p.mu.Unlock()

	_, _ = fmt.Fprintf(p.out, "  [%d/%d] Pushing %s -> %s\n", idx, p.total, label, dest)

	// The registry client sends updates while it works and normally closes the
	// channel at the end. It does not close it when it fails before starting, so
	// the reader stops on writeDone instead of waiting for the close.
	updates := make(chan v1.Update, 16)
	writeDone := make(chan struct{})
	drained := make(chan struct{})
	var last int64
	record := func(u v1.Update) {
		p.mu.Lock()
		p.bytes += u.Complete - last
		last = u.Complete
		a.update = u
		p.mu.Unlock()
	}
	go func() {
		defer close(drained)
		for {
			select {
			case u, ok := <-updates:
				if !ok {
					return
				}
				record(u)
			case <-writeDone:
				for {
					select {
					case u, ok := <-updates:
						if !ok {
							return
						}
						record(u)
					default:
						return
					}
				}
			}
		}
	}()

	err := write(updates)
	close(writeDone)
	<-drained

	p.mu.Lock()
	delete(p.active, idx)
	p.finished++
	final := a.update
	took := time.Since(a.started)
	if err != nil {
		p.failed++
	}
	p.mu.Unlock()

	if err == nil {
		_, _ = fmt.Fprintf(p.out, "  [%d/%d] Pushed %s (%s, %s)\n", idx, p.total, label, humanBytes(final.Total), roundDuration(took))
	}
	return err
}

// close stops the reporting and removes the status line.
func (p *pushProgress) close() {
	p.stopOnce.Do(func() { close(p.stop) })
	<-p.done
	p.out.clearStatus()
}

// elapsed is the time since the reporting started.
func (p *pushProgress) elapsed() time.Duration { return time.Since(p.start) }

func describe(u v1.Update) string {
	if u.Total <= 0 {
		return humanBytes(u.Complete)
	}
	return fmt.Sprintf("%s / %s (%d%%)", humanBytes(u.Complete), humanBytes(u.Total), percent(u))
}

func percent(u v1.Update) int {
	if u.Total <= 0 {
		return 0
	}
	pc := int(u.Complete * 100 / u.Total)
	if pc > 100 {
		pc = 100
	}
	if pc < 0 {
		pc = 0
	}
	return pc
}

// bar draws a text bar of the given width.
func bar(done, total, width int) string {
	if total <= 0 {
		total = 1
	}
	if done > total {
		done = total
	}
	filled := done * width / total
	return "[" + strings.Repeat("█", filled) + strings.Repeat("░", width-filled) + "]"
}

// humanBytes formats n with decimal units, like Docker does.
func humanBytes(n int64) string {
	const unit = 1000
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "kMGTPE"[exp])
}

func roundDuration(d time.Duration) time.Duration {
	if d >= time.Minute {
		return d.Round(time.Second)
	}
	return d.Round(100 * time.Millisecond)
}

// shortName trims a label like "nutanix/nai-vllm:v0.26.0-gpu" to its last path
// element so the status line stays short.
func shortName(label string) string {
	if i := strings.LastIndex(label, "/"); i >= 0 {
		return label[i+1:]
	}
	return label
}
