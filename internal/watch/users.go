// Package watch decides who is using the camera and microphone, renders
// that as a status line and notifications, and runs the event loop behind
// `camwatch watch`.
package watch

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/joeylipton/camwatch/internal/desktop"
	"github.com/joeylipton/camwatch/internal/dev"
	"github.com/joeylipton/camwatch/internal/proc"
	"github.com/joeylipton/camwatch/internal/pw"
)

// User is one process using the camera or the microphone.
type User struct {
	Kind dev.Kind
	Proc proc.Process // PID 0 when unknown (Hidden)
	Name string       // display name; not yet sanitized

	Via    string // device node path, or "pipewire"
	Source string // for PipeWire streams: the node feeding it

	// Verified: the pid comes from the kernel (an open fd, or the socket
	// peer PipeWire saw), or a self-reported pid matches the process at it.
	Verified bool
	// Hidden: the device is open, but by a process camwatch cannot see
	// (root or another user).
	Hidden bool
}

// CanTerminate reports whether the menu may offer to signal u. It
// refuses self-reported pids: an application could name any pid it likes.
func (u User) CanTerminate() bool {
	return u.Verified && !u.Hidden && u.Proc.PID > 0 && u.Proc.UID == os.Getuid()
}

// collector turns raw observations into Users. Its hooks are replaced in
// tests.
type collector struct {
	info     func(pid int) (proc.Process, error)
	isBroker func(proc.Process) bool
	uid      int
}

func newCollector() collector {
	return collector{info: proc.Info, isBroker: proc.IsBroker, uid: os.Getuid()}
}

// collect merges direct device holders, PipeWire streams and hidden holders.
//
// When PipeWire is reachable, the daemons' own holds on a device are left
// out: the graph says which application they serve. When it is not, they
// are listed as they are, so nothing goes unreported.
func (c collector) collect(devices []dev.Device, holders map[uint64][]int, streams []pw.Stream, pwOK bool, hidden map[string]bool) []User {
	var users []User
	for _, d := range devices {
		for _, pid := range holders[d.Rdev] {
			p, err := c.info(pid)
			if err != nil || (pwOK && c.isBroker(p)) {
				continue
			}
			users = append(users, User{Kind: d.Kind, Proc: p, Name: p.Name, Via: d.Path, Verified: true})
		}
	}
	for _, s := range streams {
		if u, ok := c.fromStream(s); ok {
			users = append(users, u)
		}
	}
	for _, d := range devices {
		if hidden[d.Path] {
			users = append(users, User{Kind: d.Kind, Name: "?", Via: d.Path, Hidden: true})
		}
	}
	return dedupe(users)
}

func (c collector) fromStream(s pw.Stream) (User, bool) {
	u := User{Kind: dev.Mic, Via: "pipewire", Source: s.Source}
	if s.Video {
		u.Kind = dev.Cam
	}
	if s.SecPID > 0 {
		if p, err := c.info(s.SecPID); err == nil && !c.isBroker(p) {
			// A native PipeWire client: the kernel named the peer.
			u.Proc, u.Name, u.Verified = p, p.Name, true
			return u, true
		}
	}
	// Through pipewire-pulse: only the application's own word is left.
	// Trust it when the pid it claims runs the binary it claims.
	u.Name = cmp.Or(s.Binary, s.App, "unknown")
	if s.ClaimedPID > 0 {
		if p, err := c.info(s.ClaimedPID); err == nil {
			if c.isBroker(p) {
				return User{}, false // the daemon's own plumbing, e.g. echo cancellation
			}
			u.Proc = p
			if p.UID == c.uid && s.Binary != "" && (p.Name == s.Binary || p.Comm == s.Binary || filepath.Base(p.Exe) == s.Binary) {
				u.Name, u.Verified = p.Name, true
			}
		} else {
			u.Proc = proc.Process{PID: s.ClaimedPID}
		}
	}
	return u, true
}

// dedupe merges entries for the same process and kind (a process holding
// several nodes of one camera, or reached both directly and via PipeWire)
// and sorts cameras first, then by name and pid.
func dedupe(users []User) []User {
	slices.SortStableFunc(users, func(a, b User) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name), cmp.Compare(a.Proc.PID, b.Proc.PID))
	})
	return slices.CompactFunc(users, func(a, b User) bool {
		return a.Kind == b.Kind && a.Name == b.Name && a.Proc.PID == b.Proc.PID && a.Hidden == b.Hidden
	})
}

// Rdevs returns the set of device numbers to look for in /proc.
func Rdevs(devices []dev.Device) map[uint64]bool {
	m := make(map[uint64]bool, len(devices))
	for _, d := range devices {
		m[d.Rdev] = true
	}
	return m
}

// pwTimeout bounds the PipeWire query of the one-shot commands.
const pwTimeout = 2 * time.Second

// Snapshot returns who is using the camera and microphone right now. It
// cannot see hidden holders: that takes the open/close history only
// `watch` keeps.
//
// logf, when not nil, hears why PipeWire could not be asked, in which case
// its daemons are listed as themselves.
func Snapshot(ctx context.Context, logf func(string, ...any)) []User {
	devices := dev.Discover()
	holders := proc.Holders(Rdevs(devices))
	qctx, cancel := context.WithTimeout(ctx, pwTimeout)
	defer cancel()
	streams, err := pw.Query(qctx, pw.SocketPath())
	if err != nil && logf != nil {
		logf("pipewire: %v", err)
	}
	return newCollector().collect(devices, holders, streams, err == nil, nil)
}

// Rendering.

const (
	glyphCam = "\uf03d" // FontAwesome 4 video-camera
	glyphMic = "\uf130" // FontAwesome 4 microphone
	colorCam = "#e53935"
	colorMic = "#ffa726"

	maxName = 24 // runes of a process name shown in the bar
)

// names returns the distinct display names of one kind, in order.
func names(users []User, k dev.Kind) []string {
	var out []string
	for _, u := range users {
		if u.Kind == k && !slices.Contains(out, u.Name) {
			out = append(out, u.Name)
		}
	}
	return out
}

// Line is the status line: empty when idle, so i3blocks hides the block.
//
//	pango:  <span foreground="#e53935"> zoom</span>  <span ...> firefox +1</span>
//	plain:  [CAM] zoom [MIC] firefox +1
func Line(users []User, plain bool) string {
	var parts []string
	for _, k := range []dev.Kind{dev.Cam, dev.Mic} {
		n := names(users, k)
		if len(n) == 0 {
			continue
		}
		label := Clean(n[0], maxName)
		if len(n) > 1 {
			label += " +" + strconv.Itoa(len(n)-1)
		}
		switch {
		case plain && k == dev.Cam:
			parts = append(parts, "[CAM] "+label)
		case plain:
			parts = append(parts, "[MIC] "+label)
		case k == dev.Cam:
			parts = append(parts, span(colorCam, glyphCam+" "+Escape(label)))
		default:
			parts = append(parts, span(colorMic, glyphMic+" "+Escape(label)))
		}
	}
	if plain {
		return strings.Join(parts, " ")
	}
	return strings.Join(parts, "  ")
}

func span(color, text string) string {
	return `<span foreground="` + color + `">` + text + `</span>`
}

// Clean makes a name safe to print on one line: control and format
// characters become '?' (a process name containing a newline would
// otherwise inject a line into the i3blocks or rofi protocol, and a bidi
// override could disguise it), and it is cut to max runes. Invalid UTF-8
// arrives as U+FFFD, which is printable and safe.
func Clean(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == max {
			b.WriteString("…")
			break
		}
		if !unicode.IsPrint(r) {
			r = '?'
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

var markupEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Escape escapes text for pango markup (i3blocks and dunst).
func Escape(s string) string { return markupEscaper.Replace(s) }

// Describe is a one-line account of u for notifications and menus.
func Describe(u User) string {
	if u.Hidden {
		return "a process camwatch cannot see (root or another user) has " + u.Via + " open"
	}
	s := Clean(u.Name, 64)
	if u.Proc.PID > 0 {
		s += " · pid " + strconv.Itoa(u.Proc.PID)
	}
	if !u.Verified {
		s += " (self-reported)"
	}
	return s
}

// Notifications.

// notes returns the notifications for a change from prev to cur: one per
// kind whose set of users changed. Bodies are pango-escaped.
func notes(prev, cur []User) []desktop.Notification {
	var out []desktop.Notification
	for _, k := range []dev.Kind{dev.Cam, dev.Mic} {
		was, now := names(prev, k), names(cur, k)
		if slices.Equal(was, now) {
			continue
		}
		title, icon := "Camera", "camera-web"
		if k == dev.Mic {
			title, icon = "Microphone", "audio-input-microphone"
		}
		n := desktop.Notification{Icon: icon, Tag: "camwatch-" + k.String()}
		if len(now) == 0 {
			n.Summary, n.Urgency, n.TimeoutMs = title+" off", "low", 3000
			n.Body = Escape(Clean(strings.Join(was, ", "), 128)) + " stopped"
			out = append(out, n)
			continue
		}
		n.Summary, n.Urgency = title+" on", "low"
		var lines []string
		for _, u := range cur {
			if u.Kind != k {
				continue
			}
			lines = append(lines, Escape(Describe(u)))
			switch {
			case slices.Contains(was, u.Name):
			case u.Hidden:
				n.Urgency = "critical"
			case n.Urgency != "critical":
				n.Urgency = "normal" // someone new started
			}
		}
		n.Body = strings.Join(lines, "\n")
		out = append(out, n)
	}
	return out
}

// Row is a menu line for u.
func Row(u User) string {
	parts := []string{u.Kind.String(), Clean(u.Name, maxName)}
	if u.Proc.PID > 0 {
		parts = append(parts, "pid "+strconv.Itoa(u.Proc.PID))
	}
	parts = append(parts, Via(u))
	if !u.Verified && !u.Hidden {
		parts = append(parts, "self-reported")
	}
	return strings.Join(parts, " · ")
}

// Via says how u reaches the device.
func Via(u User) string {
	if u.Source != "" {
		return fmt.Sprintf("%s (%s)", u.Via, Clean(u.Source, 48))
	}
	return u.Via
}
