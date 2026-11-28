package watch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/joeylipton/camwatch/internal/config"
	"github.com/joeylipton/camwatch/internal/desktop"
	"github.com/joeylipton/camwatch/internal/dev"
	"github.com/joeylipton/camwatch/internal/proc"
	"github.com/joeylipton/camwatch/internal/pw"
)

// Timings of the event loop.
const (
	// settle batches the burst of events one open produces (an application
	// often opens several nodes of a camera) into one /proc scan.
	settle = 20 * time.Millisecond

	// hiddenAfter is how long a device must stay open with no visible
	// holder before it is reported as held by a hidden process. It covers
	// the instant between open() and the fd appearing in /proc, and udev's
	// short probes of a newly plugged device.
	hiddenAfter = 400 * time.Millisecond

	// pwStartWait is how long the first status line waits for PipeWire, so
	// the daemons' own holds do not flash up before the graph is known.
	pwStartWait = 1500 * time.Millisecond

	pwRetryMin = 500 * time.Millisecond
	pwRetryMax = 10 * time.Second
)

// Options configure Run.
type Options struct {
	Format Format
	Config config.Config
	Notify func(desktop.Notification) // nil: no notifications
	Out    io.Writer                  // status lines, one per change
	Clicks io.Reader                  // i3blocks click events on stdin; nil to ignore
	Click  func()                     // called on a click
	// StopOnEOF ends Run when Clicks reaches EOF. i3blocks holds the write
	// end of a persistent block's stdin until it exits, and it does not
	// kill the block when it does; EOF is how a watcher learns it is
	// orphaned (after an i3 restart, say).
	StopOnEOF bool
	Logf      func(string, ...any)
}

type pwUpdate struct {
	graph pw.Graph
	ok    bool
}

// runner is the state of one Run.
type runner struct {
	o Options
	c collector
	w *dev.Watcher

	devices []dev.Device
	opens   map[string]int       // opens minus closes seen since start, per device
	suspect map[string]time.Time // devices open with no visible holder, since

	pw       pwUpdate
	log      *accessLog // nil when logging is off
	users    []User
	line     string
	reported bool
}

// Run follows the camera, microphone and screen until ctx ends, writing a
// status line to o.Out every time it changes, notifying, and recording
// every start and stop in the access log.
//
// Nothing is polled. inotify reports every open and close of a device node,
// and PipeWire pushes graph changes; each one triggers a /proc scan.
//
// The open/close events also expose holders /proc cannot show. Opens minus
// closes since start (never below zero) can only undercount the open files
// of a device. So if that count is positive while no visible process holds
// the device, something camwatch cannot see does.
func Run(ctx context.Context, o Options) error {
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	w, err := dev.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	r := &runner{o: o, c: newCollector(o.Config), w: w, opens: map[string]int{}, suspect: map[string]time.Time{}}
	if o.Config.Log != "" {
		r.log = &accessLog{path: o.Config.Log, rules: o.Config.HasRules(), logf: o.Logf}
	}
	for _, dir := range []string{"/dev", "/dev/snd"} {
		if err := w.WatchDir(dir); err != nil {
			o.Logf("watch %s: %v", dir, err)
		}
	}
	r.rediscover()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	pwCh := make(chan pwUpdate, 1)
	go followPipeWire(ctx, pwCh, o.Logf)
	clicks := make(chan struct{}, 1)
	var eof <-chan struct{} // nil, and so never ready, unless StopOnEOF
	if o.Clicks != nil {
		done := make(chan struct{})
		go func() {
			readClicks(o.Clicks, clicks)
			close(done)
		}()
		if o.StopOnEOF {
			eof = done
		}
	}

	// Wait briefly for the first word from PipeWire.
	select {
	case r.pw = <-pwCh:
	case <-time.After(pwStartWait):
	case <-ctx.Done():
		return nil
	case <-eof:
		return nil
	}

	// One pending scan, at the earliest time anything asked for.
	var (
		timer *time.Timer
		due   <-chan time.Time
		dueAt time.Time
	)
	schedule := func(d time.Duration) {
		at := time.Now().Add(d)
		if due != nil && !at.Before(dueAt) {
			return
		}
		if timer != nil {
			timer.Stop()
		}
		timer = time.NewTimer(d)
		due, dueAt = timer.C, at
	}
	if err := r.scan(time.Now(), schedule); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-eof:
			o.Logf("stdin closed: the status bar is gone")
			return nil
		case ev, ok := <-w.Events:
			if !ok {
				return errors.New("inotify stopped")
			}
			r.event(ev)
			schedule(settle)
		case u := <-pwCh:
			r.pw = u
			schedule(settle)
		case <-clicks:
			if o.Click != nil {
				o.Click()
			}
		case <-due:
			due = nil
			if err := r.scan(time.Now(), schedule); err != nil {
				return err
			}
		}
	}
}

func (r *runner) event(ev dev.Event) {
	r.o.Logf("%s %s", opName(ev.Op), ev.Path)
	switch ev.Op {
	case dev.Open:
		r.opens[ev.Path]++
	case dev.Close:
		if r.opens[ev.Path] > 0 {
			r.opens[ev.Path]--
		}
	case dev.Overflow:
		// Events were lost; start counting afresh rather than guess.
		clear(r.opens)
		r.rediscover()
	case dev.Hotplug:
		r.rediscover()
	}
}

// rediscover refreshes the device list after a hotplug and watches new nodes.
func (r *runner) rediscover() {
	if !r.w.Watched("/dev/snd") {
		_ = r.w.WatchDir("/dev/snd") // a sound card may have just appeared
	}
	r.devices = dev.Discover()
	live := map[string]bool{}
	for _, d := range r.devices {
		live[d.Path] = true
		if err := r.w.WatchDevice(d.Path); err != nil {
			r.o.Logf("watch %s: %v", d.Path, err)
		}
	}
	for p := range r.opens {
		if !live[p] {
			delete(r.opens, p)
			delete(r.suspect, p)
		}
	}
}

// scan reads /proc, decides who is using what, and reports changes.
func (r *runner) scan(now time.Time, schedule func(time.Duration)) error {
	result := proc.Scan(Rdevs(r.devices), pulseClients(r.pw.graph, r.o.Logf))
	hidden := map[string]bool{}
	var recheck time.Duration
	for _, d := range r.devices {
		if r.opens[d.Path] == 0 || len(result.Devices[d.Rdev]) > 0 {
			delete(r.suspect, d.Path)
			continue
		}
		since, ok := r.suspect[d.Path]
		if !ok {
			r.suspect[d.Path], since = now, now
		}
		if left := hiddenAfter - now.Sub(since); left <= 0 {
			hidden[d.Path] = true
		} else if recheck == 0 || left < recheck {
			recheck = left
		}
	}
	if recheck > 0 {
		schedule(recheck)
	}
	users := r.c.collect(observation{devices: r.devices, scan: result, graph: r.pw.graph, pwOK: r.pw.ok, hidden: hidden})

	if r.reported && r.o.Notify != nil {
		for _, n := range notes(r.users, users, r.o.Config) {
			r.o.Notify(n)
		}
	}
	if r.log != nil {
		r.log.record(now, r.users, users)
	}
	r.users = users
	line := Line(users, r.o.Format)
	if r.reported && line == r.line {
		return nil
	}
	r.line, r.reported = line, true
	_, err := fmt.Fprintln(r.o.Out, line)
	return err
}

// followPipeWire keeps a PipeWire connection up and sends the latest stream
// list on ch (only the newest value is kept). While PipeWire is down it
// sends ok=false and retries with backoff.
func followPipeWire(ctx context.Context, ch chan pwUpdate, logf func(string, ...any)) {
	send := func(u pwUpdate) {
		select {
		case <-ch:
		default:
		}
		ch <- u
	}
	wait := pwRetryMin
	for {
		err := pw.Watch(ctx, pw.SocketPath(), func(g pw.Graph) error {
			send(pwUpdate{graph: g, ok: true})
			wait = pwRetryMin
			return nil
		})
		if ctx.Err() != nil {
			return
		}
		logf("pipewire: %v (retrying in %v)", err, wait)
		send(pwUpdate{})
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(wait*2, pwRetryMax)
	}
}

// readClicks turns i3blocks click events into signals on ch. A persistent
// block receives one event per line on stdin: the button number, or a JSON
// object when the block sets format=json.
func readClicks(in io.Reader, ch chan<- struct{}) {
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		if button(sc.Text()) > 0 {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

func button(line string) int {
	line = strings.TrimSpace(line)
	if strings.HasPrefix(line, "{") {
		var ev struct {
			Button int `json:"button"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			return 0
		}
		return ev.Button
	}
	n, _ := strconv.Atoi(line)
	return n
}

func opName(op dev.Op) string {
	switch op {
	case dev.Open:
		return "open"
	case dev.Close:
		return "close"
	case dev.Hotplug:
		return "hotplug"
	default:
		return "overflow"
	}
}
