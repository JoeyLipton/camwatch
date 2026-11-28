// camwatch shows who is using your camera and microphone: a status-bar
// light for i3blocks, a rofi menu and a scriptable CLI.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"text/tabwriter"

	"github.com/joeylipton/camwatch/internal/desktop"
	"github.com/joeylipton/camwatch/internal/proc"
	"github.com/joeylipton/camwatch/internal/pw"
	"github.com/joeylipton/camwatch/internal/watch"
)

const (
	exitOK    = 0
	exitError = 1
	exitUsage = 2
)

const helpText = `camwatch - who is using your camera and microphone

Usage:
  camwatch [-v] [command] [options]

Commands:
  list [--json]      List the processes using the camera or microphone
                     (the default). Prints nothing when both are idle.
  status [--plain]   Print the status line once.
  watch [--plain] [--no-notify]
                     Print the status line on every change and notify when
                     it changes. Made for an i3blocks block with
                     interval=persist; clicking the block opens the menu.
  menu               rofi menu: see who is using what; terminate a process.
  version            Show the version.
  help               Show this help.

Options:
  -v, --verbose      Log device and PipeWire events to stderr.
  --plain            Status line as "[CAM] zoom [MIC] firefox" instead of
                     pango markup with FontAwesome glyphs.
  --no-notify        Do not send desktop notifications.
  --json             List as a JSON array.

i3blocks:
  [camwatch]
  command=~/.local/bin/camwatch watch
  interval=persist

Exit codes:
  0  success
  1  runtime error
  2  usage error
`

type options struct {
	verbose, plain, noNotify, json bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	cmd, o, err := parse(args)
	if err != nil {
		fmt.Fprintf(stderr, "camwatch: %v\nRun 'camwatch help' for usage.\n", err)
		return exitUsage
	}
	logf := func(string, ...any) {}
	if o.verbose {
		logf = func(format string, a ...any) { fmt.Fprintf(stderr, "camwatch: "+format+"\n", a...) }
		pw.Logf = logf
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cmd {
	case "help":
		fmt.Fprint(stdout, helpText)
	case "version":
		fmt.Fprintln(stdout, versionString())
	case "list":
		err = cmdList(ctx, stdout, o.json, logf)
	case "status":
		fmt.Fprintln(stdout, watch.Line(watch.Snapshot(ctx, logf), o.plain))
	case "watch":
		err = cmdWatch(ctx, stdout, o, logf)
	case "menu":
		err = cmdMenu(ctx, logf)
	}
	if err != nil {
		fmt.Fprintf(stderr, "camwatch: %v\n", err)
		return exitError
	}
	return exitOK
}

// parse reads the command and its options. Options may appear anywhere.
func parse(args []string) (cmd string, o options, err error) {
	allowed := map[string]map[string]bool{
		"list":    {"--json": true},
		"status":  {"--plain": true},
		"watch":   {"--plain": true, "--no-notify": true},
		"menu":    {},
		"help":    {},
		"version": {},
	}
	var flags []string
	for _, a := range args {
		switch {
		case a == "-v" || a == "--verbose":
			o.verbose = true
		case a == "-h" || a == "--help":
			return "help", o, nil
		case a == "--version":
			return "version", o, nil
		case strings.HasPrefix(a, "-"):
			flags = append(flags, a)
		case cmd == "":
			if _, ok := allowed[a]; !ok {
				return "", o, fmt.Errorf("unknown command %q", a)
			}
			cmd = a
		default:
			return "", o, fmt.Errorf("unexpected argument %q", a)
		}
	}
	if cmd == "" {
		cmd = "list"
	}
	for _, f := range flags {
		if !allowed[cmd][f] {
			return "", o, fmt.Errorf("unknown option %q for %s", f, cmd)
		}
		switch f {
		case "--json":
			o.json = true
		case "--plain":
			o.plain = true
		case "--no-notify":
			o.noNotify = true
		}
	}
	return cmd, o, nil
}

type listEntry struct {
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	PID      int    `json:"pid,omitempty"`
	Exe      string `json:"exe,omitempty"`
	Via      string `json:"via"`
	Source   string `json:"source,omitempty"`
	Verified bool   `json:"verified"`
	Hidden   bool   `json:"hidden,omitempty"`
}

func cmdList(ctx context.Context, w io.Writer, asJSON bool, logf func(string, ...any)) error {
	users := watch.Snapshot(ctx, logf)
	if asJSON {
		entries := make([]listEntry, 0, len(users))
		for _, u := range users {
			entries = append(entries, listEntry{
				Kind: u.Kind.String(), Name: u.Name, PID: u.Proc.PID, Exe: u.Proc.Exe,
				Via: u.Via, Source: u.Source, Verified: u.Verified, Hidden: u.Hidden,
			})
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	if len(users) == 0 {
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "KIND\tPID\tNAME\tVIA")
	for _, u := range users {
		pid := "-"
		if u.Proc.PID > 0 {
			pid = strconv.Itoa(u.Proc.PID)
		}
		via := watch.Via(u)
		if !u.Verified && !u.Hidden {
			via += "  (self-reported)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", u.Kind, pid, watch.Clean(u.Name, 32), via)
	}
	return tw.Flush()
}

func cmdWatch(ctx context.Context, w io.Writer, o options, logf func(string, ...any)) error {
	opts := watch.Options{Plain: o.plain, Out: w, Clicks: os.Stdin, Logf: logf}
	// Under i3blocks stdin is a pipe that closes when i3blocks exits.
	if st, err := os.Stdin.Stat(); err == nil && st.Mode()&os.ModeNamedPipe != 0 {
		opts.StopOnEOF = true
	}
	if !o.noNotify {
		opts.Notify = desktop.Notify
	}
	var menuOpen atomic.Bool
	opts.Click = func() {
		if !menuOpen.CompareAndSwap(false, true) {
			return // one menu at a time
		}
		self, err := os.Executable()
		if err != nil {
			menuOpen.Store(false)
			return
		}
		cmd := exec.Command(self, "menu")
		if err := cmd.Start(); err != nil {
			logf("menu: %v", err)
			menuOpen.Store(false)
			return
		}
		go func() {
			cmd.Wait()
			menuOpen.Store(false)
		}()
	}
	return watch.Run(ctx, opts)
}

// cmdMenu is the rofi menu: users, then one user's details, then a
// confirmation before anything is signalled.
func cmdMenu(ctx context.Context, logf func(string, ...any)) error {
	users := watch.Snapshot(ctx, logf)
	if len(users) == 0 {
		desktop.Notify(desktop.Notification{
			Summary: "Camera and microphone idle", Icon: "camera-web", Urgency: "low",
			Tag: "camwatch-menu", TimeoutMs: 3000,
		})
		return nil
	}
	rows := make([]string, len(users))
	for i, u := range users {
		rows[i] = watch.Row(u)
	}
	for {
		i, err := desktop.Pick("camwatch", "", rows)
		if err != nil {
			return ignoreCancel(err)
		}
		back, err := details(users[i])
		if !back {
			return ignoreCancel(err)
		}
	}
}

// details shows one user. It returns back=true when "back" was chosen.
func details(u watch.User) (back bool, err error) {
	var rows []string
	add := func(label, value string) {
		if value != "" {
			rows = append(rows, fmt.Sprintf("%-9s %s", label, watch.Clean(value, 120)))
		}
	}
	add("using", u.Kind.String()+" · "+watch.Via(u))
	if !u.Hidden {
		trust := "attested by the kernel"
		if !u.Verified {
			trust = "self-reported by the application, not verified"
		}
		add("pid", strconv.Itoa(u.Proc.PID)+" · "+trust)
	}
	add("exe", u.Proc.Exe)
	add("command", u.Proc.Cmdline)
	// Only worth a line when the process is not yours.
	if u.Proc.PID > 0 && u.Proc.UID != os.Getuid() {
		add("user", userName(u.Proc.UID))
	}
	terminate := -1
	if u.CanTerminate() {
		terminate = len(rows)
		rows = append(rows, "terminate (SIGTERM)…")
	}
	backRow := len(rows)
	rows = append(rows, "back")

	title := watch.Escape(watch.Describe(u))
	i, err := desktop.Pick(u.Kind.String(), title, rows)
	switch {
	case err != nil:
		return false, err
	case i == backRow:
		return true, nil
	case i != terminate:
		return false, nil
	}

	name := watch.Clean(u.Name, 32)
	confirm := []string{"no", fmt.Sprintf("yes, send SIGTERM to %s (pid %d)", name, u.Proc.PID)}
	if i, err := desktop.Pick("terminate?", title, confirm); err != nil || i != 1 {
		return false, err
	}
	note := desktop.Notification{Icon: "process-stop", Tag: "camwatch-menu", Urgency: "normal"}
	if err := proc.Terminate(u.Proc); err != nil {
		note.Summary = "Could not terminate " + name
		note.Body = watch.Escape(err.Error())
		if errors.Is(err, proc.ErrGone) {
			note.Body = "pid " + strconv.Itoa(u.Proc.PID) + " has already exited"
		}
	} else {
		note.Summary = "Sent SIGTERM to " + name
		note.Body = "pid " + strconv.Itoa(u.Proc.PID)
	}
	desktop.Notify(note)
	return false, nil
}

func userName(uid int) string {
	s := strconv.Itoa(uid)
	if u, err := user.LookupId(s); err == nil {
		return u.Username + " (" + s + ")"
	}
	return s
}

func ignoreCancel(err error) error {
	if errors.Is(err, desktop.ErrCancelled) {
		return nil
	}
	return err
}
