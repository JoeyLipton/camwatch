// Package proc finds the processes holding device nodes open and describes
// them, reading only /proc.
//
// Names come from /proc/<pid>/exe where it can be read: unlike comm or
// argv[0], a process cannot rename its executable.
package proc

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Root is the procfs mount; tests may point it elsewhere.
var Root = "/proc"

// Holders walks /proc/*/fd and returns, for each device number in want, the
// pids holding it open. Processes whose fds cannot be read (other users,
// root) are skipped: the caller detects those holders another way.
//
// Each fd is first read as a link (which never blocks) and stat'ed only if
// it points into /dev, so a hung network mount cannot stall the scan. The
// stat follows the fd itself, not the path, so a device bind-mounted under
// another name in a container still matches.
func Holders(want map[uint64]bool) map[uint64][]int {
	out := map[uint64][]int{}
	if len(want) == 0 {
		return out
	}
	procs, err := os.ReadDir(Root)
	if err != nil {
		return out
	}
	for _, p := range procs {
		pid, err := strconv.Atoi(p.Name())
		if err != nil || pid <= 0 {
			continue
		}
		dir := filepath.Join(Root, p.Name(), "fd")
		fds, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		seen := map[uint64]bool{}
		for _, fd := range fds {
			link, err := os.Readlink(filepath.Join(dir, fd.Name()))
			if err != nil || !strings.HasPrefix(link, "/dev/") {
				continue
			}
			var st syscall.Stat_t
			if syscall.Stat(filepath.Join(dir, fd.Name()), &st) != nil {
				continue
			}
			if st.Mode&syscall.S_IFMT != syscall.S_IFCHR || !want[st.Rdev] || seen[st.Rdev] {
				continue
			}
			seen[st.Rdev] = true
			out[st.Rdev] = append(out[st.Rdev], pid)
		}
	}
	return out
}

// Process describes one process.
type Process struct {
	PID     int
	Name    string // base name of the executable, or comm if exe is unreadable
	Exe     string // resolved executable path; "" if unreadable
	Comm    string // the kernel's 15-character task name
	Cmdline string // argv joined with spaces
	UID     int
	Start   uint64 // start time in clock ticks since boot; with PID, a unique identity
}

// ErrGone is returned for a pid that no longer exists.
var ErrGone = errors.New("process not found")

// Info reads what /proc says about pid.
func Info(pid int) (Process, error) {
	dir := filepath.Join(Root, strconv.Itoa(pid))
	var st syscall.Stat_t
	if err := syscall.Stat(dir, &st); err != nil {
		return Process{}, ErrGone
	}
	p := Process{PID: pid, UID: int(st.Uid)}
	if b, err := os.ReadFile(filepath.Join(dir, "comm")); err == nil {
		p.Comm = strings.TrimSpace(string(b))
	}
	if exe, err := os.Readlink(filepath.Join(dir, "exe")); err == nil {
		p.Exe = strings.TrimSuffix(exe, " (deleted)")
	}
	var argv0 string
	if b, err := os.ReadFile(filepath.Join(dir, "cmdline")); err == nil {
		argv0, _, _ = strings.Cut(string(b), "\x00")
		p.Cmdline = string(bytes.TrimSpace(bytes.ReplaceAll(bytes.TrimRight(b, "\x00"), []byte{0}, []byte{' '})))
	}
	p.Start = startTime(dir)
	p.Name = p.Comm
	if p.Exe != "" {
		p.Name = filepath.Base(p.Exe)
		if alias := filepath.Base(argv0); alias != p.Name && isAlias(dir, argv0) {
			p.Name = alias
		}
	}
	if p.Name == "" {
		p.Name = strconv.Itoa(pid)
	}
	return p, nil
}

// isAlias reports whether argv0 names the very file the process runs, as
// with multi-call binaries (arecord is a link to aplay, parec to pacat).
// Then argv0 is the friendlier name, and it is still the kernel's word: a
// process cannot borrow another program's name by setting argv[0], because
// that name would resolve to a different file.
func isAlias(dir, argv0 string) bool {
	if argv0 == "" || filepath.Base(argv0) == "." || filepath.Base(argv0) == "/" {
		return false
	}
	exe, err := os.Stat(filepath.Join(dir, "exe"))
	if err != nil {
		return false
	}
	var candidates []string
	switch {
	case filepath.IsAbs(argv0):
		candidates = []string{argv0}
	case strings.Contains(argv0, "/"):
		candidates = []string{filepath.Join(dir, "cwd", argv0)}
	default:
		for _, d := range aliasDirs {
			candidates = append(candidates, filepath.Join(d, argv0))
		}
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && os.SameFile(st, exe) {
			return true
		}
	}
	return false
}

// aliasDirs are searched for a bare argv[0].
var aliasDirs = []string{"/usr/local/bin", "/usr/bin", "/bin", "/usr/local/sbin", "/usr/sbin"}

// startTime reads field 22 of /proc/<pid>/stat. The comm field before it
// may contain spaces and parentheses, so parsing starts after the last ')'.
func startTime(dir string) uint64 {
	b, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return 0
	}
	i := bytes.LastIndexByte(b, ')')
	if i < 0 {
		return 0
	}
	f := strings.Fields(string(b[i+1:]))
	// After the comm come state (field 3) ... starttime (field 22).
	if len(f) < 20 {
		return 0
	}
	v, _ := strconv.ParseUint(f[19], 10, 64)
	return v
}

// brokers are the PipeWire daemons. They open devices on behalf of
// applications, so their holds are attributed through the PipeWire graph.
var brokers = map[string]bool{
	"pipewire":               true, // also pipewire-pulse, a symlink to it
	"wireplumber":            true,
	"pipewire-media-session": true,
}

// IsBroker reports whether p runs a PipeWire daemon binary. It checks the
// executable, which must be root-owned and not group- or world-writable, so
// a process cannot hide behind the name "pipewire".
func IsBroker(p Process) bool {
	if p.Exe == "" || !brokers[filepath.Base(p.Exe)] {
		return false
	}
	var st syscall.Stat_t
	if syscall.Stat(p.Exe, &st) != nil {
		return false
	}
	return st.Uid == 0 && st.Mode&0o022 == 0
}

// Terminate sends SIGTERM to p if, and only if, the pid still names the same
// process (same start time). It holds a pidfd across the check so the pid
// cannot be recycled between check and signal.
func Terminate(p Process) error {
	pidfd, err := pidfdOpen(p.PID)
	if err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return ErrGone
		}
		if !errors.Is(err, syscall.ENOSYS) {
			return err
		}
		// Kernels before 5.3: check, then signal by pid.
		if now, err := Info(p.PID); err != nil || now.Start != p.Start {
			return ErrGone
		}
		return syscall.Kill(p.PID, syscall.SIGTERM)
	}
	defer syscall.Close(pidfd)
	if now, err := Info(p.PID); err != nil || now.Start != p.Start {
		return ErrGone
	}
	return pidfdSendSignal(pidfd, syscall.SIGTERM)
}

// Syscall numbers shared by every architecture (since Linux 5.1 and 5.3).
const (
	sysPidfdSendSignal = 424
	sysPidfdOpen       = 434
)

func pidfdOpen(pid int) (int, error) {
	fd, _, errno := syscall.Syscall(sysPidfdOpen, uintptr(pid), 0, 0)
	if errno != 0 {
		return -1, errno
	}
	return int(fd), nil
}

func pidfdSendSignal(pidfd int, sig syscall.Signal) error {
	_, _, errno := syscall.Syscall6(sysPidfdSendSignal, uintptr(pidfd), uintptr(sig), 0, 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
