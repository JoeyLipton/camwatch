// Package desktop runs the programs camwatch talks to the desktop through:
// notify-send for notifications, and rofi, fuzzel, wofi or dmenu for the menu.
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
	"slices"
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

// ErrCancelled is returned by Pick when the menu is closed without a choice.
var ErrCancelled = errors.New("cancelled")

// Menus are the menu programs Pick can use, in the order it looks for them.
var Menus = []string{"rofi", "fuzzel", "wofi", "dmenu"}

// Menu forces one of Menus. Empty means the first one installed.
var Menu string

// FindMenu returns the menu program Pick will use.
func FindMenu() (name, path string, err error) {
	names := Menus
	if Menu != "" {
		names = []string{Menu}
	}
	for _, n := range names {
		if p, err := Find(n); err == nil {
			return n, p, nil
		}
	}
	if Menu != "" {
		return "", "", errors.New(Menu + " is not installed")
	}
	return "", "", errors.New("no menu program found: install rofi, fuzzel, wofi or dmenu")
}

// maxLines caps the menu height. The menu scrolls past it.
const maxLines = 15

var markup = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Pick shows rows in a menu and returns the index of the chosen one. mesg
// is a line of plain text shown above the rows (rofi) or as the prompt.
// Rows must not contain newlines.
func Pick(prompt, mesg string, rows []string) (int, error) {
	name, bin, err := FindMenu()
	if err != nil {
		return -1, err
	}
	lines := strconv.Itoa(min(max(len(rows), 1), maxLines))
	label := prompt
	if mesg != "" {
		label = mesg
	}
	var args []string
	switch name {
	case "rofi":
		args = []string{"-dmenu", "-i", "-no-custom", "-format", "i", "-l", lines, "-p", prompt}
		if mesg != "" {
			args = append(args, "-mesg", markup.Replace(mesg))
		}
	case "fuzzel":
		args = []string{"--dmenu", "--index", "--lines", lines, "--prompt", label + ": "}
	case "wofi":
		args = []string{"--dmenu", "--insensitive", "--lines", lines, "--prompt", label}
	default:
		args = []string{"-i", "-l", lines, "-p", label + ":"}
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
	choice := strings.TrimSuffix(out.String(), "\n")
	i := -1
	if name == "rofi" || name == "fuzzel" {
		if n, err := strconv.Atoi(choice); err == nil {
			i = n
		}
	} else {
		i = slices.Index(rows, choice) // these print the row itself
	}
	if i < 0 || i >= len(rows) {
		return -1, ErrCancelled
	}
	return i, nil
}
