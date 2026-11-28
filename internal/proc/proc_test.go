package proc

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func rdev(t *testing.T, path string) uint64 {
	t.Helper()
	var st syscall.Stat_t
	if err := syscall.Stat(path, &st); err != nil {
		t.Fatal(err)
	}
	return st.Rdev
}

func TestHoldersFindsThisProcess(t *testing.T) {
	f, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	null := rdev(t, "/dev/null")
	got := Scan(map[uint64]bool{null: true}, nil).Devices
	if !slices.Contains(got[null], os.Getpid()) {
		t.Errorf("Scan(/dev/null) = %v, does not include this process (%d)", got[null], os.Getpid())
	}
	// Each pid is listed once however many fds it has on the device.
	g, _ := os.Open("/dev/null")
	defer g.Close()
	got = Scan(map[uint64]bool{null: true}, nil).Devices
	n := 0
	for _, pid := range got[null] {
		if pid == os.Getpid() {
			n++
		}
	}
	if n != 1 {
		t.Errorf("this process listed %d times, want once", n)
	}
}

func TestHoldersIgnoresOtherDevices(t *testing.T) {
	f, _ := os.Open("/dev/null")
	defer f.Close()
	got := Scan(map[uint64]bool{rdev(t, "/dev/zero"): true}, nil).Devices
	for _, pids := range got {
		if slices.Contains(pids, os.Getpid()) {
			t.Error("this process reported holding /dev/zero")
		}
	}
}

func TestInfoSelf(t *testing.T) {
	p, err := Info(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	exe, _ := os.Executable()
	if p.Exe != exe {
		t.Errorf("Exe = %q, want %q", p.Exe, exe)
	}
	if p.Name != filepath.Base(exe) {
		t.Errorf("Name = %q, want %q", p.Name, filepath.Base(exe))
	}
	if p.UID != os.Getuid() || p.Start == 0 || p.Cmdline == "" {
		t.Errorf("Info = %+v", p)
	}
}

func TestInfoGone(t *testing.T) {
	if _, err := Info(1 << 30); !errors.Is(err, ErrGone) {
		t.Errorf("Info(missing) = %v, want ErrGone", err)
	}
}

func TestStartTimeSurvivesHostileComm(t *testing.T) {
	dir := t.TempDir()
	// comm "a) 1 2 (b" tries to shift the fields.
	stat := "4242 (a) 1 2 (b) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 987654 19\n"
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := startTime(dir); got != 987654 {
		t.Errorf("startTime = %d, want 987654", got)
	}
}

func TestIsAlias(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "aplay")
	if err := os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "arecord")
	other := filepath.Join(dir, "zoom")
	must(t, os.Symlink("aplay", link))
	must(t, os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755))
	procDir := filepath.Join(dir, "proc")
	must(t, os.Mkdir(procDir, 0o755))
	must(t, os.Symlink(real, filepath.Join(procDir, "exe")))

	if !isAlias(procDir, link) {
		t.Error("a symlink to the running binary is not an alias")
	}
	if isAlias(procDir, other) {
		t.Error("an unrelated binary counted as an alias (name borrowing)")
	}
	if isAlias(procDir, "") || isAlias(procDir, "/") {
		t.Error("empty or root argv0 counted as an alias")
	}
}

func TestIsBroker(t *testing.T) {
	// A user-owned binary named pipewire is not a broker.
	dir := t.TempDir()
	fake := filepath.Join(dir, "pipewire")
	must(t, os.WriteFile(fake, []byte("x"), 0o755))
	if IsBroker(Process{Exe: fake}) {
		t.Error("a user-owned 'pipewire' binary counted as a broker")
	}
	if IsBroker(Process{Exe: "/usr/bin/sh"}) {
		t.Error("/usr/bin/sh counted as a broker")
	}
	if st, err := os.Stat("/usr/bin/pipewire"); err == nil && st.Sys().(*syscall.Stat_t).Uid == 0 {
		if !IsBroker(Process{Exe: "/usr/bin/pipewire"}) {
			t.Error("/usr/bin/pipewire is not a broker")
		}
	}
}

func TestTerminate(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	must(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	p, err := Info(cmd.Process.Pid)
	must(t, err)

	// A stale identity (wrong start time) must not be signalled.
	stale := p
	stale.Start++
	if err := Terminate(stale); !errors.Is(err, ErrGone) {
		t.Errorf("Terminate(stale) = %v, want ErrGone", err)
	}
	select {
	case <-done:
		t.Fatal("a stale identity killed the process")
	case <-time.After(50 * time.Millisecond):
	}

	must(t, Terminate(p))
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
			t.Errorf("sleep exited with %v, want SIGTERM", err)
		}
	case <-time.After(5 * time.Second):
		cmd.Process.Kill()
		t.Fatal("process still running after Terminate")
	}
	if err := Terminate(p); !errors.Is(err, ErrGone) {
		t.Errorf("Terminate(exited) = %v, want ErrGone", err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// inodeOf returns the socket inode behind a connection's fd.
func inodeOf(t *testing.T, c *net.UnixConn) uint64 {
	t.Helper()
	sc, err := c.SyscallConn()
	must(t, err)
	var ino uint64
	must(t, sc.Control(func(fd uintptr) {
		link, err := os.Readlink(fmt.Sprintf("/proc/self/fd/%d", fd))
		must(t, err)
		var ok bool
		if ino, ok = socketInode(link); !ok {
			t.Fatalf("fd link %q is not a socket", link)
		}
	}))
	return ino
}

func TestUnixPeersAndSocketScan(t *testing.T) {
	path := filepath.Join(t.TempDir(), "native")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	must(t, err)
	defer ln.Close()
	client, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	must(t, err)
	defer client.Close()
	server, err := ln.AcceptUnix()
	must(t, err)
	defer server.Close()
	clientIno, serverIno := inodeOf(t, client), inodeOf(t, server)

	peers, err := UnixPeers(path)
	must(t, err)
	if !peers[clientIno] || peers[serverIno] || len(peers) != 1 {
		t.Fatalf("UnixPeers = %v, want only the client end %d", peers, clientIno)
	}
	if other, _ := UnixPeers(path + ".other"); len(other) != 0 {
		t.Errorf("UnixPeers(other path) = %v, want none", other)
	}
	if got := Scan(nil, peers).Sockets[clientIno]; got != os.Getpid() {
		t.Errorf("Scan found the client socket in pid %d, want %d", got, os.Getpid())
	}
}

func TestSocketInode(t *testing.T) {
	cases := map[string]uint64{"socket:[123]": 123, "socket:[]": 0, "pipe:[5]": 0, "/dev/null": 0, "socket:[12x]": 0}
	for in, want := range cases {
		if got, ok := socketInode(in); got != want || ok != (want != 0) {
			t.Errorf("socketInode(%q) = %d, %v", in, got, ok)
		}
	}
}

func TestNSpid(t *testing.T) {
	ns := NSpid(os.Getpid())
	if len(ns) == 0 || ns[len(ns)-1] == 0 || ns[0] != os.Getpid() {
		t.Errorf("NSpid(self) = %v, want it to start with %d", ns, os.Getpid())
	}
	if NSpid(1<<30) != nil {
		t.Error("NSpid(missing) is not nil")
	}
}

func TestSystemExe(t *testing.T) {
	self, err := Info(os.Getpid())
	must(t, err)
	if self.SystemExe {
		t.Error("the test binary, in a user-owned build dir, counts as a system executable")
	}
	cmd := exec.Command("sleep", "5")
	must(t, cmd.Start())
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	p, err := Info(cmd.Process.Pid)
	must(t, err)
	if st, err := os.Stat(p.Exe); err == nil && st.Sys().(*syscall.Stat_t).Uid == 0 && !p.SystemExe {
		t.Errorf("%s is root-owned but not a system executable", p.Exe)
	}
}
