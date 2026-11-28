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

// Result is what one walk of /proc/*/fd found.
type Result struct {
	// Devices maps each wanted device number to the pids holding it open.
	Devices map[uint64][]int
	// Sockets maps each wanted socket inode to the pid holding it.
	Sockets map[uint64]int
}

// Scan walks /proc/*/fd once, looking for open files of the wanted devices
// (by device number) and for the wanted sockets (by inode). Processes whose
// fds cannot be read (other users, root) are skipped: the caller detects
// those holders another way.
//
// Each fd is first read as a link, which never blocks, and stat'ed only if
// it points into /dev, so a hung network mount cannot stall the scan. The
// stat follows the fd itself, not the path, so a device bind-mounted under
// another name in a container still matches.
func Scan(devices, sockets map[uint64]bool) Result {
	r := Result{Devices: map[uint64][]int{}, Sockets: map[uint64]int{}}
	if len(devices) == 0 && len(sockets) == 0 {
		return r
	}
	procs, err := os.ReadDir(Root)
	if err != nil {
		return r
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
			if err != nil {
				continue
			}
			if ino, ok := socketInode(link); ok {
				if sockets[ino] {
					r.Sockets[ino] = pid
				}
				continue
			}
			if !strings.HasPrefix(link, "/dev/") || len(devices) == 0 {
				continue
			}
			var st syscall.Stat_t
			if syscall.Stat(filepath.Join(dir, fd.Name()), &st) != nil {
				continue
			}
			if st.Mode&syscall.S_IFMT != syscall.S_IFCHR || !devices[st.Rdev] || seen[st.Rdev] {
				continue
			}
			seen[st.Rdev] = true
			r.Devices[st.Rdev] = append(r.Devices[st.Rdev], pid)
		}
	}
	return r
}

// socketInode parses an fd link of the form "socket:[12345]".
func socketInode(link string) (uint64, bool) {
	rest, ok := strings.CutPrefix(link, "socket:[")
	if !ok || !strings.HasSuffix(rest, "]") {
		return 0, false
	}
	ino, err := strconv.ParseUint(rest[:len(rest)-1], 10, 64)
	return ino, err == nil
}

// NSpid returns the pid of a process in each pid namespace it is in, from
// the host's outward: the last one is what the process sees as its own pid
// (in a Flatpak sandbox, say).
func NSpid(pid int) []int {
	b, err := os.ReadFile(filepath.Join(Root, strconv.Itoa(pid), "status"))
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(b), "\n") {
		if rest, ok := strings.CutPrefix(line, "NSpid:"); ok {
			var out []int
			for _, f := range strings.Fields(rest) {
				if n, err := strconv.Atoi(f); err == nil {
					out = append(out, n)
				}
			}
			return out
		}
	}
	return nil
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
	// SystemExe: the executable is owned by root and not writable by group
	// or others, as a package manager installs it. A user cannot plant a
	// program there, so its name means something.
	SystemExe bool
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
	// Stat through the exe link, so it works inside other mount namespaces.
	var exe syscall.Stat_t
	if syscall.Stat(filepath.Join(dir, "exe"), &exe) == nil {
		p.SystemExe = exe.Uid == 0 && exe.Mode&0o022 == 0
	}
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

// List returns every process /proc shows.
func List() []Process {
	entries, _ := os.ReadDir(Root)
	var out []Process
	for _, e := range entries {
		if pid, err := strconv.Atoi(e.Name()); err == nil {
			if p, err := Info(pid); err == nil {
				out = append(out, p)
			}
		}
	}
	return out
}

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
