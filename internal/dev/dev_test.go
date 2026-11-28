package dev

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func touch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestDiscover(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"video0", "video10", "videodev", "snd/pcmC0D0c", "snd/pcmC0D0p", "snd/pcmC1D7c", "snd/controlC0", "null"} {
		touch(t, filepath.Join(root, n))
	}
	got := discover(root, false)
	want := []struct {
		name string
		kind Kind
	}{{"snd/pcmC0D0c", Mic}, {"snd/pcmC1D7c", Mic}, {"video0", Cam}, {"video10", Cam}}
	if len(got) != len(want) {
		t.Fatalf("discover = %+v, want %d devices", got, len(want))
	}
	for i, w := range want {
		if got[i].Path != filepath.Join(root, w.name) || got[i].Kind != w.kind {
			t.Errorf("device %d = %+v, want %s (%v)", i, got[i], w.name, w.kind)
		}
	}
	// Regular files are not devices on a real /dev.
	if n := len(discover(root, true)); n != 0 {
		t.Errorf("discover(charOnly) found %d regular files", n)
	}
}

func TestIsDeviceName(t *testing.T) {
	cases := []struct {
		dir, name string
		want      bool
	}{
		{"/dev", "video2", true},
		{"/dev", "snd", true},
		{"/dev", "ttyS0", false},
		{"/dev/snd", "pcmC0D0c", true},
		{"/dev/snd", "pcmC0D0p", false},
		{"/dev/snd", "controlC0", false},
	}
	for _, c := range cases {
		if got := IsDeviceName(c.dir, c.name); got != c.want {
			t.Errorf("IsDeviceName(%q, %q) = %v, want %v", c.dir, c.name, got, c.want)
		}
	}
}

func next(t *testing.T, w *Watcher) Event {
	t.Helper()
	select {
	case ev := <-w.Events:
		return ev
	case <-time.After(5 * time.Second):
		t.Fatal("no inotify event")
		return Event{}
	}
}

func TestWatcherOpenClose(t *testing.T) {
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	path := filepath.Join(t.TempDir(), "video0")
	touch(t, path)
	if err := w.WatchDevice(path); err != nil {
		t.Fatal(err)
	}
	if !w.Watched(path) {
		t.Error("Watched = false after WatchDevice")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if ev := next(t, w); ev != (Event{Path: path, Op: Open}) {
		t.Errorf("after open: %+v", ev)
	}
	f.Close()
	if ev := next(t, w); ev != (Event{Path: path, Op: Close}) {
		t.Errorf("after close: %+v", ev)
	}
}

func TestWatcherHotplug(t *testing.T) {
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	dir := t.TempDir()
	if err := w.WatchDir(dir); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(dir, "ttyS9")) // not a capture device: ignored
	touch(t, filepath.Join(dir, "video7"))
	if ev := next(t, w); ev != (Event{Path: filepath.Join(dir, "video7"), Op: Hotplug}) {
		t.Errorf("after create: %+v", ev)
	}
	// A watched device node that goes away is forgotten.
	dev := filepath.Join(dir, "video7")
	if err := w.WatchDevice(dev); err != nil {
		t.Fatal(err)
	}
	os.Remove(dev)
	deadline := time.After(5 * time.Second)
	for w.Watched(dev) {
		select {
		case <-w.Events:
		case <-deadline:
			t.Fatal("watch on a removed device node was not dropped")
		}
	}
}

func TestCloseStopsReader(t *testing.T) {
	w, err := NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	select {
	case _, ok := <-w.Events:
		if ok {
			t.Error("event after Close")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Events not closed after Close")
	}
}
