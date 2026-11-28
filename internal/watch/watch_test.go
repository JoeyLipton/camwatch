package watch

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/joeylipton/camwatch/internal/desktop"
	"github.com/joeylipton/camwatch/internal/dev"
	"github.com/joeylipton/camwatch/internal/proc"
	"github.com/joeylipton/camwatch/internal/pw"
)

const me = 1000

// A fake process table.
var procs = map[int]proc.Process{
	10:  {PID: 10, Name: "pipewire", Exe: "/usr/bin/pipewire", UID: me},
	11:  {PID: 11, Name: "pipewire", Exe: "/usr/bin/pipewire", Comm: "pipewire-pulse", UID: me},
	100: {PID: 100, Name: "zoom", Exe: "/opt/zoom/zoom", UID: me},
	200: {PID: 200, Name: "firefox", Exe: "/usr/lib/firefox/firefox", Comm: "firefox", UID: me},
	300: {PID: 300, Name: "obs", Exe: "/usr/bin/obs", UID: me},
	400: {PID: 400, Name: "bash", Exe: "/usr/bin/bash", UID: me},
	500: {PID: 500, Name: "firefox", Exe: "/usr/lib/firefox/firefox", UID: 0},
}

func fakeCollector() collector {
	return collector{
		info: func(pid int) (proc.Process, error) {
			if p, ok := procs[pid]; ok {
				return p, nil
			}
			return proc.Process{}, proc.ErrGone
		},
		isBroker: func(p proc.Process) bool { return p.Exe == "/usr/bin/pipewire" },
		uid:      me,
	}
}

var (
	video0 = dev.Device{Path: "/dev/video0", Kind: dev.Cam, Rdev: 1}
	pcm    = dev.Device{Path: "/dev/snd/pcmC0D0c", Kind: dev.Mic, Rdev: 2}
	devs   = []dev.Device{video0, pcm}
)

func one(t *testing.T, users []User) User {
	t.Helper()
	if len(users) != 1 {
		t.Fatalf("got %d users, want 1: %+v", len(users), users)
	}
	return users[0]
}

func TestDirectHolderIsVerified(t *testing.T) {
	u := one(t, fakeCollector().collect(devs, map[uint64][]int{1: {100}}, nil, true, nil))
	if u.Kind != dev.Cam || u.Name != "zoom" || u.Proc.PID != 100 || !u.Verified || u.Via != "/dev/video0" {
		t.Errorf("user = %+v", u)
	}
}

func TestBrokerHoldsAttributedThroughPipeWire(t *testing.T) {
	c := fakeCollector()
	holders := map[uint64][]int{1: {10}, 2: {10}}
	if users := c.collect(devs, holders, nil, true, nil); len(users) != 0 {
		t.Errorf("broker holds listed while PipeWire is reachable: %+v", users)
	}
	// Without the graph nothing may disappear: the daemon is listed itself.
	users := c.collect(devs, holders, nil, false, nil)
	if len(users) != 2 || users[0].Name != "pipewire" || users[1].Name != "pipewire" {
		t.Errorf("PipeWire down: %+v", users)
	}
}

func TestNativeStreamUsesKernelPID(t *testing.T) {
	// The app claims to be zoom; the socket peer is obs. The kernel wins.
	s := pw.Stream{Video: true, SecPID: 300, Binary: "zoom", ClaimedPID: 100, Source: "Integrated Camera"}
	u := one(t, fakeCollector().collect(devs, nil, []pw.Stream{s}, true, nil))
	if u.Name != "obs" || u.Proc.PID != 300 || !u.Verified || u.Kind != dev.Cam {
		t.Errorf("user = %+v", u)
	}
}

func TestPulseStreamVerification(t *testing.T) {
	cases := []struct {
		name     string
		stream   pw.Stream
		wantName string
		verified bool
	}{
		{"claim matches", pw.Stream{SecPID: 11, Binary: "firefox", ClaimedPID: 200}, "firefox", true},
		{"claim names another binary", pw.Stream{SecPID: 11, Binary: "zoom", ClaimedPID: 400}, "zoom", false},
		{"claimed pid gone", pw.Stream{SecPID: 11, Binary: "zoom", ClaimedPID: 999}, "zoom", false},
		{"claimed pid of another user", pw.Stream{SecPID: 11, Binary: "firefox", ClaimedPID: 500}, "firefox", false},
		{"no claim at all", pw.Stream{SecPID: 11, App: "Some App"}, "Some App", false},
	}
	for _, c := range cases {
		u := one(t, fakeCollector().collect(devs, nil, []pw.Stream{c.stream}, true, nil))
		if u.Name != c.wantName || u.Verified != c.verified || u.Kind != dev.Mic {
			t.Errorf("%s: user = %+v, want name %q verified %v", c.name, u, c.wantName, c.verified)
		}
		if !c.verified && u.CanTerminate() {
			t.Errorf("%s: an unverified pid can be terminated", c.name)
		}
	}
}

func TestDaemonPlumbingStreamsHidden(t *testing.T) {
	// echo-cancel and friends run inside the daemon.
	s := pw.Stream{SecPID: 10, Binary: "pipewire", ClaimedPID: 10}
	if users := fakeCollector().collect(devs, nil, []pw.Stream{s}, true, nil); len(users) != 0 {
		t.Errorf("daemon-internal stream listed: %+v", users)
	}
}

func TestHiddenAndDedupe(t *testing.T) {
	c := fakeCollector()
	holders := map[uint64][]int{1: {100}}
	streams := []pw.Stream{
		{Video: true, SecPID: 100}, // zoom again, through PipeWire
		{SecPID: 11, Binary: "firefox", ClaimedPID: 200},
	}
	users := c.collect(devs, holders, streams, true, map[string]bool{"/dev/snd/pcmC0D0c": true})
	var got []string
	for _, u := range users {
		got = append(got, u.Kind.String()+":"+u.Name)
	}
	if want := "camera:zoom mic:? mic:firefox"; strings.Join(got, " ") != want {
		t.Errorf("users = %v, want %s", got, want)
	}
	if !users[1].Hidden || users[1].CanTerminate() {
		t.Errorf("hidden user = %+v", users[1])
	}
}

func TestLine(t *testing.T) {
	users := []User{
		{Kind: dev.Cam, Name: "zoom"},
		{Kind: dev.Mic, Name: "firefox"},
		{Kind: dev.Mic, Name: "firefox"}, // same name, another pid: counted once
		{Kind: dev.Mic, Name: "obs"},
	}
	if got, want := Line(users, true), "[CAM] zoom [MIC] firefox +1"; got != want {
		t.Errorf("plain = %q, want %q", got, want)
	}
	want := `<span foreground="#e53935">` + glyphCam + ` zoom</span>  <span foreground="#ffa726">` + glyphMic + ` firefox +1</span>`
	if got := Line(users, false); got != want {
		t.Errorf("pango = %q\nwant  %q", got, want)
	}
	if got := Line(nil, false); got != "" {
		t.Errorf("idle line = %q, want empty", got)
	}
}

func TestLineCannotBeInjected(t *testing.T) {
	evil := []User{{Kind: dev.Cam, Name: "x</span><span foreground=\"#000\">\nfake line\u202e"}}
	got := Line(evil, false)
	if strings.Contains(got, "\n") || strings.Count(got, "<span") != 1 || strings.Contains(got, "\u202e") {
		t.Errorf("hostile name broke out of the line: %q", got)
	}
	if got := Line(evil, true); strings.Contains(got, "\n") {
		t.Errorf("plain line contains a newline: %q", got)
	}
}

func TestClean(t *testing.T) {
	if got := Clean("abcdef", 3); got != "abc…" {
		t.Errorf("Clean truncation = %q", got)
	}
	if got := Clean("a\tb\x00c\xffd", 10); got != "a?b?c\uFFFDd" {
		t.Errorf("Clean = %q", got)
	}
}

func TestNotes(t *testing.T) {
	zoom := User{Kind: dev.Cam, Name: "zoom", Proc: proc.Process{PID: 100}, Verified: true}
	obs := User{Kind: dev.Cam, Name: "obs", Proc: proc.Process{PID: 300}, Verified: true}
	ghost := User{Kind: dev.Mic, Name: "?", Via: "/dev/snd/pcmC0D0c", Hidden: true}

	check := func(name string, prev, cur []User, want ...string) {
		t.Helper()
		var got []string
		for _, n := range notes(prev, cur) {
			got = append(got, n.Summary+"/"+n.Urgency)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%s: notes = %v, want %v", name, got, want)
		}
	}
	check("start", nil, []User{zoom}, "Camera on/normal")
	check("no change", []User{zoom}, []User{zoom})
	check("second app", []User{zoom}, []User{zoom, obs}, "Camera on/normal")
	check("one of two stops", []User{obs, zoom}, []User{zoom}, "Camera on/low")
	check("stop", []User{zoom}, nil, "Camera off/low")
	check("hidden holder", nil, []User{ghost}, "Microphone on/critical")
	check("both", nil, []User{zoom, ghost}, "Camera on/normal", "Microphone on/critical")

	n := notes(nil, []User{{Kind: dev.Mic, Name: "<b>x</b>", Proc: proc.Process{PID: 7}}})[0]
	if strings.Contains(n.Body, "<b>") || !strings.Contains(n.Body, "self-reported") || n.Tag != "camwatch-mic" {
		t.Errorf("note = %+v", n)
	}
}

func TestButton(t *testing.T) {
	cases := map[string]int{"1": 1, " 3\n": 3, `{"button":2,"x":10}`: 2, "": 0, "junk": 0, "{bad": 0}
	for in, want := range cases {
		if got := button(in); got != want {
			t.Errorf("button(%q) = %d, want %d", in, got, want)
		}
	}
}

// TestHiddenHolderNeedsToPersist drives the runner's scan with a device
// that is open (by the inotify count) but held by nobody visible.
func TestHiddenHolderNeedsToPersist(t *testing.T) {
	var out bytes.Buffer
	var notified []desktop.Notification
	ghostCam := dev.Device{Path: "/dev/video9", Kind: dev.Cam, Rdev: 0xdead_beef_0000}
	r := &runner{
		o: Options{Plain: true, Out: &out, Notify: func(n desktop.Notification) { notified = append(notified, n) },
			Logf: func(string, ...any) {}},
		c:       fakeCollector(),
		devices: []dev.Device{ghostCam},
		opens:   map[string]int{},
		suspect: map[string]time.Time{},
		pw:      pwUpdate{ok: true},
	}
	var scheduled time.Duration
	schedule := func(d time.Duration) { scheduled = d }
	t0 := time.Now()

	must(t, r.scan(t0, schedule)) // idle
	r.event(dev.Event{Path: ghostCam.Path, Op: dev.Open})
	must(t, r.scan(t0.Add(settle), schedule)) // open, no visible holder yet
	if strings.TrimSpace(out.String()) != "" || scheduled != hiddenAfter {
		t.Fatalf("reported before confirming: out %q, recheck in %v", out.String(), scheduled)
	}
	must(t, r.scan(t0.Add(settle+hiddenAfter), schedule))
	if got := lastLine(out.String()); got != "[CAM] ?" {
		t.Fatalf("after %v: line %q, want [CAM] ?", hiddenAfter, got)
	}
	if len(notified) != 1 || notified[0].Urgency != "critical" {
		t.Errorf("notifications = %+v", notified)
	}

	r.event(dev.Event{Path: ghostCam.Path, Op: dev.Close})
	r.event(dev.Event{Path: ghostCam.Path, Op: dev.Close}) // a close of a pre-start open
	if r.opens[ghostCam.Path] != 0 {
		t.Errorf("open count %d, want 0 (never negative)", r.opens[ghostCam.Path])
	}
	must(t, r.scan(t0.Add(time.Second), schedule))
	if got := lastLine(out.String()); got != "" {
		t.Errorf("after close: line %q, want empty", got)
	}
}

// A device opened and closed between scans never shows up.
func TestBriefOpenNotReported(t *testing.T) {
	var out bytes.Buffer
	r := &runner{
		o: Options{Plain: true, Out: &out, Logf: func(string, ...any) {}}, c: fakeCollector(),
		devices: []dev.Device{{Path: "/dev/video9", Kind: dev.Cam, Rdev: 0xdead_beef_0001}},
		opens:   map[string]int{}, suspect: map[string]time.Time{},
	}
	r.event(dev.Event{Path: "/dev/video9", Op: dev.Open})
	r.event(dev.Event{Path: "/dev/video9", Op: dev.Close})
	must(t, r.scan(time.Now(), func(time.Duration) { t.Error("recheck scheduled for a closed device") }))
	if strings.TrimSpace(out.String()) != "" {
		t.Errorf("line %q, want empty", out.String())
	}
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	return lines[len(lines)-1]
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestReadClicksSignalsAndEnds(t *testing.T) {
	ch := make(chan struct{}, 1)
	readClicks(strings.NewReader("1\njunk\n"), ch) // returns at EOF
	select {
	case <-ch:
	default:
		t.Error("a click was not signalled")
	}
}
