package watch

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joeylipton/camwatch/internal/config"
	"github.com/joeylipton/camwatch/internal/desktop"
	"github.com/joeylipton/camwatch/internal/dev"
	"github.com/joeylipton/camwatch/internal/proc"
	"github.com/joeylipton/camwatch/internal/pw"
)

const me = 1000

// A fake process table.
var procs = map[int]proc.Process{
	10:  {PID: 10, Name: "pipewire", Exe: "/usr/bin/pipewire", UID: me, SystemExe: true},
	11:  {PID: 11, Name: "pipewire", Exe: "/usr/bin/pipewire", Comm: "pipewire-pulse", UID: me, SystemExe: true},
	100: {PID: 100, Name: "zoom", Exe: "/opt/zoom/zoom", UID: me, SystemExe: true},
	200: {PID: 200, Name: "firefox", Exe: "/usr/lib/firefox/firefox", UID: me, SystemExe: true},
	300: {PID: 300, Name: "obs", Exe: "/usr/bin/obs", UID: me, SystemExe: true},
	400: {PID: 400, Name: "bash", Exe: "/usr/bin/bash", UID: me, SystemExe: true},
	500: {PID: 500, Name: "firefox", Exe: "/usr/lib/firefox/firefox", UID: 0, SystemExe: true},
	600: {PID: 600, Name: "firefox", Exe: "/app/lib/firefox/firefox", UID: me, SystemExe: true}, // in a sandbox
	601: {PID: 601, Name: "discord", Exe: "/app/discord/Discord", UID: me, SystemExe: true},     // another sandbox
	700: {PID: 700, Name: "firefox", Exe: "/home/me/.cache/x/firefox", UID: me},                 // planted
}

// Pids inside sandboxes, as /proc/<pid>/status NSpid has them.
var nspids = map[int][]int{600: {600, 2}, 601: {601, 2}}

func fakeCollector(cfg config.Config) collector {
	return collector{
		info: func(pid int) (proc.Process, error) {
			if p, ok := procs[pid]; ok {
				return p, nil
			}
			return proc.Process{}, proc.ErrGone
		},
		isBroker: func(p proc.Process) bool { return p.Exe == "/usr/bin/pipewire" },
		nspid: func(pid int) []int {
			if ns, ok := nspids[pid]; ok {
				return ns
			}
			return []int{pid}
		},
		uid: me,
		cfg: cfg,
	}
}

func rules(t *testing.T, text string) config.Config {
	t.Helper()
	c, err := config.Parse(strings.NewReader(text), "test")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var (
	video0 = dev.Device{Path: "/dev/video0", Kind: dev.Cam, Rdev: 1}
	pcm    = dev.Device{Path: "/dev/snd/pcmC0D0c", Kind: dev.Mic, Rdev: 2}
	devs   = []dev.Device{video0, pcm}
)

// holding builds a scan result: device holders, and PulseAudio connections
// (one socket per pid listed).
func holding(devices map[uint64][]int, pulse ...int) proc.Result {
	r := proc.Result{Devices: devices, Sockets: map[uint64]int{}}
	for i, pid := range pulse {
		r.Sockets[uint64(9000+i)] = pid
	}
	return r
}

func streams(claims map[pw.Claim]int, s ...pw.Stream) pw.Graph {
	return pw.Graph{Streams: s, Claims: claims}
}

func one(t *testing.T, users []User) User {
	t.Helper()
	if len(users) != 1 {
		t.Fatalf("got %d users, want 1: %+v", len(users), users)
	}
	return users[0]
}

func TestDirectHolderIsVerified(t *testing.T) {
	o := observation{devices: devs, scan: holding(map[uint64][]int{1: {100}}), pwOK: true}
	u := one(t, fakeCollector(config.Default()).collect(o))
	if u.Kind != dev.Cam || u.Name != "zoom" || u.Proc.PID != 100 || !u.Verified || u.Via != "/dev/video0" || u.Unexpected {
		t.Errorf("user = %+v", u)
	}
}

func TestBrokerHoldsAttributedThroughPipeWire(t *testing.T) {
	c := fakeCollector(config.Default())
	scan := holding(map[uint64][]int{1: {10}, 2: {10}})
	if users := c.collect(observation{devices: devs, scan: scan, pwOK: true}); len(users) != 0 {
		t.Errorf("broker holds listed while PipeWire is reachable: %+v", users)
	}
	// Without the graph nothing may disappear: the daemon is listed itself.
	users := c.collect(observation{devices: devs, scan: scan})
	if len(users) != 2 || users[0].Name != "pipewire" || users[1].Name != "pipewire" {
		t.Errorf("PipeWire down: %+v", users)
	}
}

func TestNativeStreamUsesKernelPID(t *testing.T) {
	// The app claims to be zoom; the socket peer is obs. The kernel wins.
	s := pw.Stream{Media: pw.Camera, SecPID: 300, Binary: "zoom", ClaimedPID: 100, Source: "Integrated Camera"}
	u := one(t, fakeCollector(config.Default()).collect(observation{graph: streams(nil, s), pwOK: true}))
	if u.Name != "obs" || u.Proc.PID != 300 || !u.Verified || u.Kind != dev.Cam {
		t.Errorf("user = %+v", u)
	}
}

func TestScreenStream(t *testing.T) {
	s := pw.Stream{Media: pw.Screen, SecPID: 300, Source: "xdpw_stream"}
	u := one(t, fakeCollector(config.Default()).collect(observation{graph: streams(nil, s), pwOK: true}))
	if u.Kind != dev.Screen || u.Name != "obs" || !u.Verified {
		t.Errorf("user = %+v", u)
	}
}

func TestDaemonPlumbingStreamsLeftOut(t *testing.T) {
	// echo-cancel and friends run inside the daemon.
	s := pw.Stream{SecPID: 10, Binary: "pipewire", ClaimedPID: 10}
	if users := fakeCollector(config.Default()).collect(observation{graph: streams(nil, s), pwOK: true}); len(users) != 0 {
		t.Errorf("daemon-internal stream listed: %+v", users)
	}
}

func TestPulseClaims(t *testing.T) {
	ff := pw.Claim{PID: 200, Binary: "firefox"}
	cases := []struct {
		name     string
		stream   pw.Stream
		claims   map[pw.Claim]int
		pulse    []int // pids holding a PulseAudio connection
		wantName string
		wantPID  int
		verified bool
	}{
		{"backed by its connection", pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 200},
			map[pw.Claim]int{ff: 1}, []int{200}, "firefox", 200, true},
		{"no connection: not backed", pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 200},
			map[pw.Claim]int{ff: 1}, nil, "firefox", 200, false},
		{"impostor: two clients claim firefox, firefox has one connection",
			pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 200},
			map[pw.Claim]int{ff: 2}, []int{200, 400}, "firefox", 200, false},
		{"two connections, two honest claims", pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 200},
			map[pw.Claim]int{ff: 2}, []int{200, 200}, "firefox", 200, true},
		{"claims another binary", pw.Stream{Pulse: true, Binary: "zoom", ClaimedPID: 400},
			map[pw.Claim]int{{PID: 400, Binary: "zoom"}: 1}, []int{400}, "zoom", 400, false},
		{"another user's process", pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 500},
			map[pw.Claim]int{{PID: 500, Binary: "firefox"}: 1}, []int{500}, "firefox", 500, false},
		{"in a sandbox: pid 2 there is 600 here", pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 2},
			map[pw.Claim]int{{PID: 2, Binary: "firefox"}: 1}, []int{600, 601}, "firefox", 600, true},
		{"in another sandbox", pw.Stream{Pulse: true, Binary: "Discord", ClaimedPID: 2},
			map[pw.Claim]int{{PID: 2, Binary: "Discord"}: 1}, []int{600, 601}, "discord", 601, true},
		{"no claim at all", pw.Stream{Pulse: true, App: "Some App"}, nil, nil, "Some App", 0, false},
	}
	for _, tc := range cases {
		o := observation{graph: streams(tc.claims, tc.stream), scan: holding(nil, tc.pulse...), pwOK: true}
		u := one(t, fakeCollector(config.Default()).collect(o))
		if u.Name != tc.wantName || u.Proc.PID != tc.wantPID || u.Verified != tc.verified {
			t.Errorf("%s: user = %+v, want %q pid %d verified %v", tc.name, u, tc.wantName, tc.wantPID, tc.verified)
		}
		if !tc.verified && (u.Proc.Exe != "" || u.CanTerminate()) {
			t.Errorf("%s: an unverified user shows another process's details or can be terminated: %+v", tc.name, u)
		}
	}
}

func TestImpostorNotMergedIntoTheRealUser(t *testing.T) {
	// Firefox records through a native client; something else claims to
	// be firefox over PulseAudio, with firefox's pid.
	g := streams(map[pw.Claim]int{{PID: 200, Binary: "firefox"}: 1},
		pw.Stream{SecPID: 200},
		pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 200})
	users := fakeCollector(config.Default()).collect(observation{graph: g, pwOK: true})
	if len(users) != 2 || users[0].Verified == users[1].Verified {
		t.Errorf("users = %+v, want the verified firefox and the unverified claim apart", users)
	}
}

func TestHiddenAndDedupe(t *testing.T) {
	scan := holding(map[uint64][]int{1: {100}}, 200)
	g := streams(map[pw.Claim]int{{PID: 200, Binary: "firefox"}: 1},
		pw.Stream{Media: pw.Camera, SecPID: 100}, // zoom again, through PipeWire
		pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 200})
	users := fakeCollector(config.Default()).collect(observation{devices: devs, scan: scan, graph: g, pwOK: true,
		hidden: map[string]bool{"/dev/snd/pcmC0D0c": true}})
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

func TestExpectRules(t *testing.T) {
	c := fakeCollector(rules(t, "expect = firefox\nexpect camera = /opt/zoom/zoom\n"))
	scan := holding(map[uint64][]int{1: {100, 300}, 2: {700}}, 200)
	g := streams(map[pw.Claim]int{{PID: 200, Binary: "firefox"}: 1, {PID: 999, Binary: "firefox"}: 1},
		pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 200},
		pw.Stream{Pulse: true, Binary: "firefox", ClaimedPID: 999})
	users := c.collect(observation{devices: devs, scan: scan, graph: g, pwOK: true})
	want := map[string]bool{ // kind:name:pid -> unexpected
		"camera:obs:300":  true,  // not listed
		"camera:zoom:100": false, // listed by path
		"mic:firefox:200": false, // listed by name: a system executable, and verified
		"mic:firefox:700": true,  // named firefox, but planted in the home directory
		"mic:firefox:999": true,  // a claim nothing backs up
	}
	for _, u := range users {
		key := u.Kind.String() + ":" + u.Name + ":" + strconv.Itoa(u.Proc.PID)
		exp, ok := want[key]
		if !ok {
			t.Errorf("unexpected entry %s", key)
			continue
		}
		if u.Unexpected != exp {
			t.Errorf("%s: Unexpected = %v, want %v", key, u.Unexpected, exp)
		}
		delete(want, key)
	}
	if len(want) != 0 {
		t.Errorf("missing users: %v", want)
	}
}

// Rendering.

var callUsers = []User{
	{Kind: dev.Cam, Name: "zoom", Proc: proc.Process{PID: 100}, Verified: true},
	{Kind: dev.Mic, Name: "firefox", Proc: proc.Process{PID: 200}, Verified: true},
	{Kind: dev.Mic, Name: "firefox", Proc: proc.Process{PID: 201}, Verified: true}, // same name: counted once
	{Kind: dev.Mic, Name: "obs", Proc: proc.Process{PID: 300}, Verified: true, Unexpected: true},
	{Kind: dev.Screen, Name: "obs", Proc: proc.Process{PID: 300}, Verified: true},
}

func TestLineFormats(t *testing.T) {
	if got, want := Line(callUsers, FormatPlain), "[CAM] zoom [MIC] firefox +1 [SCR] obs"; got != want {
		t.Errorf("plain = %q, want %q", got, want)
	}
	want := `<span foreground="#e53935">` + "\uf03d" + ` zoom</span>  <span foreground="#ffa726">` + "\uf130" +
		` firefox +1</span>  <span foreground="#5294e2">` + "\uf108" + ` obs</span>`
	if got := Line(callUsers, FormatI3blocks); got != want {
		t.Errorf("i3blocks = %q\nwant       %q", got, want)
	}
	want = "%{F#e53935}\uf03d zoom%{F-}  %{F#ffa726}\uf130 firefox +1%{F-}  %{F#5294e2}\uf108 obs%{F-}"
	if got := Line(callUsers, FormatPolybar); got != want {
		t.Errorf("polybar = %q\nwant      %q", got, want)
	}
	for _, f := range []Format{FormatI3blocks, FormatPlain, FormatPolybar} {
		if got := Line(nil, f); got != "" {
			t.Errorf("idle line in format %d = %q, want empty", f, got)
		}
	}
}

func TestWaybar(t *testing.T) {
	var out struct {
		Text, Tooltip, Alt string
		Class              []string
	}
	if err := json.Unmarshal([]byte(Line(callUsers, FormatWaybar)), &out); err != nil {
		t.Fatal(err)
	}
	if out.Text != Line(callUsers, FormatI3blocks) || out.Alt != "camera" {
		t.Errorf("text %q alt %q", out.Text, out.Alt)
	}
	if strings.Join(out.Class, ",") != "camera,mic,screen,unexpected" {
		t.Errorf("class = %v", out.Class)
	}
	if !strings.Contains(out.Tooltip, "Camera: zoom · pid 100") || !strings.Contains(out.Tooltip, "Microphone: obs · pid 300 · not expected") {
		t.Errorf("tooltip = %q", out.Tooltip)
	}
	if idle := Line(nil, FormatWaybar); idle != `{"text":"","tooltip":"","class":[],"alt":""}` {
		t.Errorf("idle waybar = %s", idle)
	}
}

func TestLinesCannotBeInjected(t *testing.T) {
	evil := []User{{Kind: dev.Cam, Name: "x</span><span foreground=\"#000\">\nfake line\u202e%{A1:rm -rf ~:}click%{A}"}}
	for _, f := range []Format{FormatI3blocks, FormatPlain, FormatPolybar, FormatWaybar} {
		got := Line(evil, f)
		if strings.Contains(got, "\n") || strings.Contains(got, "\u202e") {
			t.Errorf("format %d: hostile name broke the line: %q", f, got)
		}
		if f != FormatPlain && strings.Count(got, "<span") > 1 {
			t.Errorf("format %d: markup injected: %q", f, got)
		}
		if f == FormatPolybar && strings.Contains(got, "%{A") {
			t.Errorf("polybar: action tag injected: %q", got)
		}
	}
}

func TestErrorLine(t *testing.T) {
	if got := ErrorLine(FormatPlain, "bad <config>"); got != "camwatch: bad <config>" {
		t.Errorf("plain = %q", got)
	}
	if got := ErrorLine(FormatI3blocks, "bad <config>"); !strings.Contains(got, "bad &lt;config&gt;") {
		t.Errorf("i3blocks = %q", got)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(ErrorLine(FormatWaybar, "x")), &out); err != nil || out["text"] != "camwatch: x" {
		t.Errorf("waybar = %v, %v", out, err)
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

// Notifications.

func summaries(ns []desktop.Notification) string {
	var s []string
	for _, n := range ns {
		s = append(s, n.Summary+"/"+n.Urgency)
	}
	return strings.Join(s, ",")
}

func TestNotesWithoutRules(t *testing.T) {
	zoom := User{Kind: dev.Cam, Name: "zoom", Proc: proc.Process{PID: 100}, Verified: true}
	obs := User{Kind: dev.Cam, Name: "obs", Proc: proc.Process{PID: 300}, Verified: true}
	ghost := User{Kind: dev.Mic, Name: "?", Via: "/dev/snd/pcmC0D0c", Hidden: true}
	share := User{Kind: dev.Screen, Name: "obs", Proc: proc.Process{PID: 300}, Verified: true}
	cfg := config.Default()
	cases := []struct {
		name      string
		prev, cur []User
		want      string
	}{
		{"start", nil, []User{zoom}, "Camera on/normal"},
		{"no change", []User{zoom}, []User{zoom}, ""},
		{"second app", []User{zoom}, []User{zoom, obs}, "Camera on/normal"},
		{"one of two stops", []User{obs, zoom}, []User{zoom}, "Camera on/low"},
		{"stop", []User{zoom}, nil, "Camera off/low"},
		{"hidden holder", nil, []User{ghost}, "Unexpected microphone use/critical"},
		{"screen", nil, []User{share}, "Screen sharing on/normal"},
	}
	for _, tc := range cases {
		if got := summaries(notes(tc.prev, tc.cur, cfg)); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	n := notes(nil, []User{{Kind: dev.Mic, Name: "<b>x</b>", Proc: proc.Process{PID: 7}}}, cfg)[0]
	if strings.Contains(n.Body, "<b>") || !strings.Contains(n.Body, "self-reported") || n.Tag != "camwatch-mic" {
		t.Errorf("note = %+v", n)
	}
}

func TestNotesWithRules(t *testing.T) {
	expected := User{Kind: dev.Mic, Name: "firefox", Proc: proc.Process{PID: 200}, Verified: true}
	stranger := User{Kind: dev.Mic, Name: "rec", Proc: proc.Process{PID: 666}, Verified: true, Unexpected: true}
	check := func(policy, name string, prev, cur []User, want string) {
		t.Helper()
		cfg := rules(t, "expect = firefox\nnotify = "+policy)
		if got := summaries(notes(prev, cur, cfg)); got != want {
			t.Errorf("notify=%s, %s: %q, want %q", policy, name, got, want)
		}
	}
	check("all", "expected starts", nil, []User{expected}, "Microphone on/low")
	check("all", "stranger starts", []User{expected}, []User{expected, stranger}, "Unexpected microphone use/critical")
	check("all", "expected stops", []User{expected}, nil, "Microphone off/low")
	check("unexpected", "expected starts", nil, []User{expected}, "")
	check("unexpected", "stranger starts", nil, []User{stranger}, "Unexpected microphone use/critical")
	check("unexpected", "stranger stops", []User{stranger}, nil, "")
	check("none", "stranger starts", nil, []User{stranger}, "")
	n := notes(nil, []User{stranger}, rules(t, "expect = firefox"))[0]
	if !strings.Contains(n.Body, "rec · pid 666 · not expected") {
		t.Errorf("body = %q", n.Body)
	}
}

// The access log.

func TestAccessLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state", "camwatch", "access.log")
	l := &accessLog{path: path, rules: true, logf: t.Logf}
	zoom := User{Kind: dev.Cam, Name: "zoom", Proc: proc.Process{PID: 100, Exe: "/opt/zoom/zoom"}, Via: "/dev/video0", Verified: true}
	claim := User{Kind: dev.Mic, Name: "my app", Proc: proc.Process{PID: 9}, Via: "pipewire", Source: "Digital Microphone", Unexpected: true}
	t0 := time.Date(2026, 11, 28, 16, 41, 7, 0, time.UTC)
	l.record(t0, nil, []User{zoom})
	l.record(t0.Add(time.Second), []User{zoom}, []User{zoom, claim})
	l.record(t0.Add(2*time.Second), []User{zoom, claim}, nil)
	l.record(t0.Add(3*time.Second), nil, nil) // nothing changed: nothing written

	got, err := ReadLog(path)
	if err != nil {
		t.Fatal(err)
	}
	want := `2026-11-28T16:41:07Z on  camera zoom pid=100 exe=/opt/zoom/zoom via=/dev/video0 trust=kernel expected=yes
2026-11-28T16:41:08Z on  mic "my app" pid=9 via=pipewire source="Digital Microphone" trust=self-reported expected=no
2026-11-28T16:41:09Z off camera zoom pid=100 exe=/opt/zoom/zoom via=/dev/video0 trust=kernel expected=yes
2026-11-28T16:41:09Z off mic "my app" pid=9 via=pipewire source="Digital Microphone" trust=self-reported expected=no
`
	if string(got) != want {
		t.Errorf("log:\n%s\nwant:\n%s", got, want)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("log mode = %v, %v; want 0600", st.Mode().Perm(), err)
	}
	if st, err := os.Stat(filepath.Dir(path)); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("log dir mode = %v, %v; want 0700", st.Mode().Perm(), err)
	}

	// A second watcher does not write while the first holds the lock.
	other := &accessLog{path: path, logf: t.Logf}
	other.record(t0, nil, []User{zoom})
	if again, _ := ReadLog(path); !bytes.Equal(again, got) {
		t.Error("a second watcher wrote to the log")
	}
}

func TestAccessLogRotates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "access.log")
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), logMax), 0o600); err != nil {
		t.Fatal(err)
	}
	l := &accessLog{path: path, logf: t.Logf}
	l.record(time.Now(), nil, []User{{Kind: dev.Cam, Name: "zoom", Via: "/dev/video0", Verified: true}})
	if st, err := os.Stat(path + ".1"); err != nil || st.Size() != logMax {
		t.Errorf("rotated log: %v, %v", st, err)
	}
	cur, _ := os.ReadFile(path)
	if !strings.Contains(string(cur), " on  camera zoom ") || len(cur) > 200 {
		t.Errorf("new log = %q", cur)
	}
	all, _ := ReadLog(path)
	if len(all) != logMax+len(cur) || !bytes.HasSuffix(all, cur) {
		t.Error("ReadLog does not put the rotated log first")
	}
}

func TestLogValue(t *testing.T) {
	cases := map[string]string{"zoom": "zoom", "my app": `"my app"`, "a=b": `"a=b"`, "": `""`, "x\"y": `"x\"y"`}
	for in, want := range cases {
		if got := logValue(in); got != want {
			t.Errorf("logValue(%q) = %s, want %s", in, got, want)
		}
	}
}

// The event loop.

func TestButton(t *testing.T) {
	cases := map[string]int{"1": 1, " 3\n": 3, `{"button":2,"x":10}`: 2, "": 0, "junk": 0, "{bad": 0}
	for in, want := range cases {
		if got := button(in); got != want {
			t.Errorf("button(%q) = %d, want %d", in, got, want)
		}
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

func newRunner(out *bytes.Buffer, notify func(desktop.Notification), devices ...dev.Device) *runner {
	return &runner{
		o:       Options{Format: FormatPlain, Out: out, Notify: notify, Config: config.Default(), Logf: func(string, ...any) {}},
		c:       fakeCollector(config.Default()),
		devices: devices,
		opens:   map[string]int{},
		suspect: map[string]time.Time{},
		pw:      pwUpdate{ok: true},
	}
}

// TestHiddenHolderNeedsToPersist drives the runner's scan with a device
// that is open (by the inotify count) but held by nobody visible.
func TestHiddenHolderNeedsToPersist(t *testing.T) {
	var out bytes.Buffer
	var notified []desktop.Notification
	ghostCam := dev.Device{Path: "/dev/video9", Kind: dev.Cam, Rdev: 0xdead_beef_0000}
	r := newRunner(&out, func(n desktop.Notification) { notified = append(notified, n) }, ghostCam)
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
	r := newRunner(&out, nil, dev.Device{Path: "/dev/video9", Kind: dev.Cam, Rdev: 0xdead_beef_0001})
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
