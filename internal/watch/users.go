// Package watch decides who is using the camera, microphone and screen,
// renders that as a status line, notifications and an access log, and runs
// the event loop behind `camwatch watch`.
package watch

import (
	"cmp"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joeylipton/camwatch/internal/config"
	"github.com/joeylipton/camwatch/internal/dev"
	"github.com/joeylipton/camwatch/internal/proc"
	"github.com/joeylipton/camwatch/internal/pw"
)

// User is one process using the camera, the microphone or the screen.
type User struct {
	Kind dev.Kind
	Proc proc.Process // PID 0 when unknown; only a PID when unverified
	Name string       // display name; not yet sanitized

	Via    string // device node path, or "pipewire"
	Source string // for PipeWire streams: the node feeding it

	// Verified: the kernel vouches for the pid: an open fd, the socket peer
	// PipeWire saw, or a PulseAudio connection the claimed process holds.
	Verified bool
	// Hidden: the device is open, but by a process camwatch cannot see
	// (root or another user).
	Hidden bool
	// Unexpected: there are expect rules, and this user matches none.
	Unexpected bool
}

// CanTerminate reports whether the menu may offer to signal u. It refuses
// pids the kernel does not vouch for: a program could name any pid it likes.
func (u User) CanTerminate() bool {
	return u.Verified && !u.Hidden && u.Proc.PID > 0 && u.Proc.UID == os.Getuid()
}

// observation is everything one scan saw.
type observation struct {
	devices []dev.Device
	scan    proc.Result // device holders, and holders of PulseAudio connections
	graph   pw.Graph
	pwOK    bool            // PipeWire answered
	hidden  map[string]bool // devices open with no visible holder
}

// collector turns observations into Users. Its hooks are replaced in tests.
type collector struct {
	info     func(pid int) (proc.Process, error)
	isBroker func(proc.Process) bool
	nspid    func(pid int) []int
	uid      int
	cfg      config.Config
}

func newCollector(cfg config.Config) collector {
	return collector{info: proc.Info, isBroker: proc.IsBroker, nspid: proc.NSpid, uid: os.Getuid(), cfg: cfg}
}

// collect merges direct device holders, PipeWire streams and hidden holders.
//
// When PipeWire is reachable, the daemons' own holds on a device are left
// out: the graph says which application they serve. When it is not, they
// are listed as they are, so nothing goes unreported.
func (c collector) collect(o observation) []User {
	var users []User
	for _, d := range o.devices {
		for _, pid := range o.scan.Devices[d.Rdev] {
			p, err := c.info(pid)
			if err != nil || (o.pwOK && c.isBroker(p)) {
				continue
			}
			users = append(users, User{Kind: d.Kind, Proc: p, Name: p.Name, Via: d.Path, Verified: true})
		}
	}
	conns := map[int]int{}
	for _, pid := range o.scan.Sockets {
		conns[pid]++
	}
	for _, s := range o.graph.Streams {
		if u, ok := c.fromStream(s, conns, o.graph.Claims); ok {
			users = append(users, u)
		}
	}
	for _, d := range o.devices {
		if o.hidden[d.Path] {
			users = append(users, User{Kind: d.Kind, Name: "?", Via: d.Path, Hidden: true})
		}
	}
	if c.cfg.HasRules() {
		for i, u := range users {
			users[i].Unexpected = !u.Verified || u.Hidden ||
				!c.cfg.Expected(u.Kind, u.Name, u.Proc.Exe, u.Proc.SystemExe)
		}
	}
	return dedupe(users)
}

var mediaKind = map[pw.Media]dev.Kind{pw.Microphone: dev.Mic, pw.Camera: dev.Cam, pw.Screen: dev.Screen}

func (c collector) fromStream(s pw.Stream, conns map[int]int, claims map[pw.Claim]int) (User, bool) {
	u := User{Kind: mediaKind[s.Media], Via: "pipewire", Source: s.Source}
	if !s.Pulse {
		if s.SecPID <= 0 {
			u.Name = cmp.Or(s.Binary, s.App, "unknown")
			return u, true
		}
		p, err := c.info(s.SecPID)
		switch {
		case err != nil:
			u.Name, u.Proc = cmp.Or(s.Binary, s.App, "unknown"), proc.Process{PID: s.SecPID}
		case c.isBroker(p):
			return User{}, false // the daemon's own plumbing, such as echo cancellation
		default:
			// A native PipeWire client: the kernel named the socket's peer.
			u.Proc, u.Name, u.Verified = p, p.Name, true
		}
		return u, true
	}

	// A PulseAudio client. pipewire-pulse passes on only what the program
	// says about itself, so the kernel's list of who is connected to the
	// PulseAudio socket has to back the claim up.
	if p, ok := c.resolvePulse(s, conns, claims); ok {
		u.Proc, u.Name, u.Verified = p, p.Name, true
		return u, true
	}
	// Unverified: show the claim, and nothing about whatever process
	// happens to have the claimed pid, which may be the one impersonated.
	u.Name = cmp.Or(s.Binary, s.App, "unknown")
	u.Proc = proc.Process{PID: s.ClaimedPID}
	return u, true
}

// resolvePulse finds the process behind a PulseAudio claim, if the kernel
// backs it up. The process must hold a connection to the PulseAudio socket
// and run the binary it claims, and no more clients may make the claim than
// it has connections; otherwise one of them is lying.
//
// The claimed pid is the program's own view of itself, which inside a pid
// namespace (a Flatpak sandbox) is not the host pid; NSpid maps it back.
func (c collector) resolvePulse(s pw.Stream, conns map[int]int, claims map[pw.Claim]int) (proc.Process, bool) {
	if s.ClaimedPID <= 0 || s.Binary == "" {
		return proc.Process{}, false
	}
	var candidates []int
	if conns[s.ClaimedPID] > 0 {
		candidates = append(candidates, s.ClaimedPID)
	}
	for pid := range conns {
		if ns := c.nspid(pid); pid != s.ClaimedPID && len(ns) > 1 && ns[len(ns)-1] == s.ClaimedPID {
			candidates = append(candidates, pid)
		}
	}
	var found []proc.Process
	for _, pid := range candidates {
		p, err := c.info(pid)
		if err == nil && p.UID == c.uid && !c.isBroker(p) && runs(p, s.Binary) {
			found = append(found, p)
		}
	}
	if len(found) != 1 || claims[pw.Claim{PID: s.ClaimedPID, Binary: s.Binary}] > conns[found[0].PID] {
		return proc.Process{}, false
	}
	return found[0], true
}

// runs reports whether p runs the binary a program named. libpulse reports
// the base name of the executable.
func runs(p proc.Process, binary string) bool {
	return binary == p.Name || (p.Exe != "" && binary == filepath.Base(p.Exe))
}

// dedupe merges entries for the same process and kind (a process holding
// several nodes of one camera, or reached both directly and via PipeWire)
// and sorts by kind, then name and pid. Entries that differ in what is known
// about them are kept apart, so an impostor never hides inside the real one.
func dedupe(users []User) []User {
	slices.SortStableFunc(users, func(a, b User) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), strings.Compare(a.Name, b.Name), cmp.Compare(a.Proc.PID, b.Proc.PID))
	})
	return slices.CompactFunc(users, func(a, b User) bool {
		return a.Kind == b.Kind && a.Name == b.Name && a.Proc.PID == b.Proc.PID &&
			a.Hidden == b.Hidden && a.Verified == b.Verified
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

// pulseClients returns the client ends of the connections to the PulseAudio
// socket, when the graph has a PulseAudio stream whose claim needs checking.
func pulseClients(g pw.Graph, logf func(string, ...any)) map[uint64]bool {
	if !slices.ContainsFunc(g.Streams, func(s pw.Stream) bool { return s.Pulse }) {
		return nil
	}
	peers, err := proc.UnixPeers(pw.PulseSocketPath())
	if err != nil {
		logf("pulse connections: %v", err)
	}
	return peers
}

// pwTimeout bounds the PipeWire query of the one-shot commands.
const pwTimeout = 2 * time.Second

// Snapshot returns who is using the camera, microphone and screen right
// now. It cannot see hidden holders: that takes the open/close history only
// `watch` keeps.
//
// logf hears why PipeWire could not be asked, in which case its daemons
// are listed as themselves.
func Snapshot(ctx context.Context, cfg config.Config, logf func(string, ...any)) []User {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	devices := dev.Discover()
	qctx, cancel := context.WithTimeout(ctx, pwTimeout)
	defer cancel()
	graph, err := pw.Query(qctx, pw.SocketPath())
	if err != nil {
		logf("pipewire: %v", err)
	}
	scan := proc.Scan(Rdevs(devices), pulseClients(graph, logf))
	return newCollector(cfg).collect(observation{devices: devices, scan: scan, graph: graph, pwOK: err == nil})
}
