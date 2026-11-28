package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeBin puts an executable shell script named name first on PATH.
func fakeBin(t *testing.T, name, script string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return dir
}

func TestPick(t *testing.T) {
	Menu = "rofi"
	t.Cleanup(func() { Menu = "" })
	dir := fakeBin(t, "rofi", `cat > "$(dirname "$0")/stdin"; printf '%s\n' "$@" > "$(dirname "$0")/args"; echo 1`)
	i, err := Pick("camwatch", "", []string{"a", "b", "c"})
	if err != nil || i != 1 {
		t.Fatalf("Pick = %d, %v; want 1", i, err)
	}
	stdin, _ := os.ReadFile(filepath.Join(dir, "stdin"))
	if string(stdin) != "a\nb\nc" {
		t.Errorf("rofi stdin = %q", stdin)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args"))
	for _, want := range []string{"-dmenu", "-no-custom", "-format\ni\n", "-l\n3\n", "-p\ncamwatch\n"} {
		if !strings.Contains(string(args), want) {
			t.Errorf("rofi args %q lack %q", args, want)
		}
	}
}

func TestPickCancelAndOutOfRange(t *testing.T) {
	Menu = "rofi"
	t.Cleanup(func() { Menu = "" })
	fakeBin(t, "rofi", "exit 1")
	if _, err := Pick("p", "", []string{"a"}); !errors.Is(err, ErrCancelled) {
		t.Errorf("Escape: %v, want ErrCancelled", err)
	}
	fakeBin(t, "rofi", "echo 7")
	if _, err := Pick("p", "", []string{"a"}); !errors.Is(err, ErrCancelled) {
		t.Errorf("out-of-range index: %v, want ErrCancelled", err)
	}
}

func TestNotifyArgs(t *testing.T) {
	dir := fakeBin(t, "notify-send", `printf '%s\n' "$@" > "$(dirname "$0")/args.tmp"; mv "$(dirname "$0")/args.tmp" "$(dirname "$0")/args"`)
	Notify(Notification{Summary: "-Camera on", Body: "zoom", Icon: "camera-web", Urgency: "normal", Tag: "camwatch-camera", TimeoutMs: 3000})
	var args []byte
	for range 100 {
		if b, err := os.ReadFile(filepath.Join(dir, "args")); err == nil {
			args = b
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	want := "-a\ncamwatch\n-u\nnormal\n-i\ncamera-web\n-t\n3000\n-h\nstring:x-dunst-stack-tag:camwatch-camera\n--\n-Camera on\nzoom\n"
	if string(args) != want {
		t.Errorf("notify-send args:\n%s\nwant:\n%s", args, want)
	}
}

func TestEnvFillsSessionBus(t *testing.T) {
	run := t.TempDir()
	if err := os.WriteFile(filepath.Join(run, "bus"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "")
	t.Setenv("XDG_RUNTIME_DIR", run)
	want := "DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(run, "bus")
	found := false
	for _, e := range env() {
		found = found || e == want
	}
	if !found {
		t.Errorf("env() lacks %s", want)
	}
}

func TestFindFallsBackToStandardDirs(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if p, err := Find("sh"); err != nil || !filepath.IsAbs(p) {
		t.Errorf("Find(sh) with a stripped PATH = %q, %v", p, err)
	}
	if _, err := Find("camwatch-no-such-program"); err == nil {
		t.Error("Find(missing): no error")
	}
}

func TestPickOtherMenus(t *testing.T) {
	t.Cleanup(func() { Menu = "" })
	rows := []string{"camera · zoom", "mic · firefox"}
	cases := []struct{ menu, script, wantArg string }{
		{"fuzzel", "echo 1", "--index"},
		{"wofi", "echo 'mic · firefox'", "--dmenu"},
		{"dmenu", "echo 'mic · firefox'", "-l"},
	}
	for _, c := range cases {
		Menu = c.menu
		dir := fakeBin(t, c.menu, `printf '%s\n' "$@" > "$(dirname "$0")/args"; `+c.script)
		i, err := Pick("camwatch", "zoom · pid 4", rows)
		if err != nil || i != 1 {
			t.Errorf("%s: Pick = %d, %v; want 1", c.menu, i, err)
		}
		args, _ := os.ReadFile(filepath.Join(dir, "args"))
		if !strings.Contains(string(args), c.wantArg) || !strings.Contains(string(args), "zoom · pid 4") {
			t.Errorf("%s: args %q", c.menu, args)
		}
	}
	Menu = "dmenu"
	fakeBin(t, "dmenu", "echo 'typed something else'")
	if _, err := Pick("p", "", rows); !errors.Is(err, ErrCancelled) {
		t.Errorf("dmenu free text: %v, want ErrCancelled", err)
	}
	Menu = "camwatch-no-such-menu"
	if _, _, err := FindMenu(); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("FindMenu(missing) = %v", err)
	}
}
