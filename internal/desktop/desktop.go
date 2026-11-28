// Package desktop runs the programs camwatch talks to the desktop through:
// notify-send for notifications and rofi for the menu.
//
// Commands started from an i3 keybinding or an i3blocks click can inherit a
// stripped PATH and environment, so programs are also looked for in the
// standard directories, and the session bus address is filled in when it
// is missing.
package desktop

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Find returns the path of a program from PATH or the standard directories.
func Find(name string) (string, error) {
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, dir := range []string{"/usr/bin", "/usr/local/bin", "/bin"} {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New(name + ": not found")
}

// env returns the environment for desktop programs, with
// DBUS_SESSION_BUS_ADDRESS set to the systemd user bus if it is missing.
func env() []string {
	e := os.Environ()
	if os.Getenv("DBUS_SESSION_BUS_ADDRESS") != "" {
		return e
	}
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if dir == "" {
		dir = "/run/user/" + strconv.Itoa(os.Getuid())
	}
	if bus := filepath.Join(dir, "bus"); exists(bus) {
		e = append(e, "DBUS_SESSION_BUS_ADDRESS=unix:path="+bus)
	}
	return e
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Notification is what Notify shows.
type Notification struct {
	Summary, Body string
	Icon          string
	Urgency       string // low, normal or critical
	Tag           string // dunst replaces an older notification with the same tag
	TimeoutMs     int    // 0: the daemon's default
}

// Notify shows n with notify-send without waiting for it. It does nothing
// when notify-send is not installed: notifications are a convenience, never
// a reason to fail.
func Notify(n Notification) {
	bin, err := Find("notify-send")
	if err != nil {
		return
	}
	args := []string{"-a", "camwatch"}
	if n.Urgency != "" {
		args = append(args, "-u", n.Urgency)
	}
	if n.Icon != "" {
		args = append(args, "-i", n.Icon)
	}
	if n.TimeoutMs > 0 {
		args = append(args, "-t", strconv.Itoa(n.TimeoutMs))
	}
	if n.Tag != "" {
		args = append(args, "-h", "string:x-dunst-stack-tag:"+n.Tag)
	}
	// "--" so a summary starting with '-' is not read as an option.
	args = append(args, "--", n.Summary, n.Body)
	cmd := exec.Command(bin, args...)
	cmd.Env = env()
	if cmd.Start() == nil {
		go cmd.Wait() // reap; the caller never waits for the notification
	}
}

// maxLines caps the menu height; rofi scrolls beyond it.
const maxLines = 15

// ErrCancelled is returned by Pick when the menu is dismissed.
var ErrCancelled = errors.New("cancelled")

// Pick shows rows in a rofi menu and returns the index of the chosen one.
// rofi returns the index (-format i), so rows need not be unique, and
// rows cannot contain newlines (the caller cleans them).
func Pick(prompt, mesg string, rows []string) (int, error) {
	bin, err := Find("rofi")
	if err != nil {
		return -1, errors.New("rofi is not installed")
	}
	// -l sizes the menu to its rows instead of the theme's default height.
	lines := strconv.Itoa(min(max(len(rows), 1), maxLines))
	args := []string{"-dmenu", "-i", "-no-custom", "-format", "i", "-l", lines, "-p", prompt}
	if mesg != "" {
		args = append(args, "-mesg", mesg)
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = env()
	cmd.Stdin = strings.NewReader(strings.Join(rows, "\n"))
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return -1, ErrCancelled // Escape
		}
		return -1, err
	}
	i, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil || i < 0 || i >= len(rows) {
		return -1, ErrCancelled
	}
	return i, nil
}
