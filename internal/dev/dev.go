// Package dev finds the camera and microphone device nodes and watches them
// with inotify, which reports every open and close of a device node without
// polling and without camwatch opening the device itself.
package dev

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

// Kind is what a device captures.
type Kind uint8

const (
	Cam Kind = iota
	Mic
	// Screen is a screen being captured through PipeWire (a screencast
	// portal). It has no device node.
	Screen
)

// Kinds lists every kind, in display order.
var Kinds = []Kind{Cam, Mic, Screen}

func (k Kind) String() string {
	switch k {
	case Cam:
		return "camera"
	case Mic:
		return "mic"
	default:
		return "screen"
	}
}

// ParseKind is the inverse of String.
func ParseKind(s string) (Kind, bool) {
	for _, k := range Kinds {
		if k.String() == s {
			return k, true
		}
	}
	return 0, false
}

// Device is a capture device node.
type Device struct {
	Path string
	Kind Kind
	Rdev uint64 // device number, matched against open fds in /proc
}

// Discover returns the V4L2 video nodes (/dev/video*) and ALSA capture PCMs
// (/dev/snd/pcmC*D*c), sorted by path.
func Discover() []Device { return discover("/dev", true) }

func discover(root string, charOnly bool) []Device {
	var out []Device
	add := func(pattern string, kind Kind) {
		paths, _ := filepath.Glob(filepath.Join(root, pattern))
		for _, p := range paths {
			var st syscall.Stat_t
			if syscall.Stat(p, &st) != nil {
				continue
			}
			if charOnly && st.Mode&syscall.S_IFMT != syscall.S_IFCHR {
				continue
			}
			out = append(out, Device{Path: p, Kind: kind, Rdev: st.Rdev})
		}
	}
	add("video[0-9]*", Cam)
	add("snd/pcmC*D*c", Mic)
	slices.SortFunc(out, func(a, b Device) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// IsDeviceName reports whether a name created or deleted in dir is one
// Discover would return (or the snd directory itself), so hotplug can
// trigger a rediscovery.
func IsDeviceName(dir, name string) bool {
	switch filepath.Base(dir) {
	case "snd":
		return strings.HasPrefix(name, "pcmC") && strings.HasSuffix(name, "c")
	default:
		return strings.HasPrefix(name, "video") || name == "snd"
	}
}

// Op is what happened to a watched path.
type Op uint8

const (
	Open     Op = iota + 1 // a device node was opened
	Close                  // an open file of a device node was released
	Hotplug                // a device node appeared or went away
	Overflow               // the kernel dropped events; counts are unreliable
)

// Event is one inotify event.
type Event struct {
	Path string
	Op   Op
}

const (
	deviceMask = syscall.IN_OPEN | syscall.IN_CLOSE_WRITE | syscall.IN_CLOSE_NOWRITE
	dirMask    = syscall.IN_CREATE | syscall.IN_DELETE | syscall.IN_ONLYDIR
)

// Watcher delivers inotify events for device nodes and their directories.
type Watcher struct {
	Events chan Event

	f    *os.File
	mu   sync.Mutex
	wds  map[int32]watch
	path map[string]int32
}

type watch struct {
	path string
	dir  bool
}

// NewWatcher starts an inotify instance and its reader goroutine.
func NewWatcher() (*Watcher, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, os.NewSyscallError("inotify_init1", err)
	}
	w := &Watcher{
		Events: make(chan Event, 256),
		// A non-blocking fd joins Go's poller, so Close unblocks Read.
		f:    os.NewFile(uintptr(fd), "inotify"),
		wds:  map[int32]watch{},
		path: map[string]int32{},
	}
	go w.read()
	return w, nil
}

// Close stops the watcher and closes Events.
func (w *Watcher) Close() error { return w.f.Close() }

// WatchDevice watches a device node for opens and closes.
func (w *Watcher) WatchDevice(path string) error { return w.add(path, deviceMask, false) }

// WatchDir watches a directory for device nodes appearing or going away.
func (w *Watcher) WatchDir(path string) error { return w.add(path, dirMask, true) }

func (w *Watcher) add(path string, mask uint32, dir bool) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.path[path]; ok {
		return nil
	}
	sc, err := w.f.SyscallConn()
	if err != nil {
		return err
	}
	var wd int
	var werr error
	if err := sc.Control(func(fd uintptr) {
		wd, werr = syscall.InotifyAddWatch(int(fd), path, mask)
	}); err != nil {
		return err
	}
	if werr != nil {
		return &os.PathError{Op: "inotify_add_watch", Path: path, Err: werr}
	}
	w.wds[int32(wd)] = watch{path: path, dir: dir}
	w.path[path] = int32(wd)
	return nil
}

// Watched reports whether path is currently watched.
func (w *Watcher) Watched(path string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.path[path]
	return ok
}

func (w *Watcher) read() {
	defer close(w.Events)
	buf := make([]byte, 64*(syscall.SizeofInotifyEvent+syscall.NAME_MAX+1))
	for {
		n, err := w.f.Read(buf)
		if err != nil {
			if errors.Is(err, os.ErrClosed) {
				return
			}
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return
		}
		for off := 0; off+syscall.SizeofInotifyEvent <= n; {
			raw := (*syscall.InotifyEvent)(unsafe.Pointer(&buf[off]))
			nameLen := int(raw.Len)
			end := off + syscall.SizeofInotifyEvent + nameLen
			if end > n {
				break
			}
			name := strings.TrimRight(string(buf[off+syscall.SizeofInotifyEvent:end]), "\x00")
			off = end
			if ev, ok := w.translate(raw.Wd, raw.Mask, name); ok {
				w.Events <- ev
			}
		}
	}
}

func (w *Watcher) translate(wd int32, mask uint32, name string) (Event, bool) {
	if mask&syscall.IN_Q_OVERFLOW != 0 {
		return Event{Op: Overflow}, true
	}
	w.mu.Lock()
	wt, ok := w.wds[wd]
	if ok && mask&syscall.IN_IGNORED != 0 {
		// The node was removed (or unwatched): forget the descriptor.
		delete(w.wds, wd)
		delete(w.path, wt.path)
	}
	w.mu.Unlock()
	switch {
	case !ok:
		return Event{}, false
	case mask&syscall.IN_IGNORED != 0:
		return Event{Path: wt.path, Op: Hotplug}, true
	case wt.dir:
		if mask&(syscall.IN_CREATE|syscall.IN_DELETE) != 0 && IsDeviceName(wt.path, name) {
			return Event{Path: filepath.Join(wt.path, name), Op: Hotplug}, true
		}
	case mask&syscall.IN_OPEN != 0:
		return Event{Path: wt.path, Op: Open}, true
	case mask&(syscall.IN_CLOSE_WRITE|syscall.IN_CLOSE_NOWRITE) != 0:
		return Event{Path: wt.path, Op: Close}, true
	}
	return Event{}, false
}
