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

	"github.com/joeylipton/camwatch/internal/config"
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

const helpText = `camwatch - who is using your camera, microphone and screen

Usage:
  camwatch [-v] [command] [options]

Commands:
  list [--json]      List the processes using the camera, microphone or
                     screen (the default). Prints nothing when all are idle.
  status [--format F]
                     Print the status line once.
  watch [--format F] [--no-notify]
                     Print the status line on every change, notify, and log
                     every start and stop. Made for a status bar; clicking an
                     i3blocks block opens the menu.
  menu               rofi menu: see who is using what; terminate a process.
  log                Print the access log.
  version            Show the version.
  help               Show this help.

Options:
  -v, --verbose      Log device and PipeWire events to stderr.
  --format F         Status line format: i3blocks (pango markup with
                     FontAwesome glyphs, the default), plain, polybar or
                     waybar (JSON).
  --plain            Same as --format plain.
  --no-notify        Do not send desktop notifications.
  --json             List as a JSON array.

Configuration, all optional, in ~/.config/camwatch/config:
  expect = firefox zoom    Programs you expect. Anything else gets an urgent
  expect mic = discord     notification; "expect mic|camera|screen" for one.
  notify = all             Or unexpected (only those), or none.
  log = off                Or a path; ~/.local/state/camwatch/access.log
                           by default.
See camwatch(1) for the details.

i3blocks:
  [camwatch]
  command=~/.local/bin/camwatch watch
  interval=persist

Exit codes: 0 success, 1 runtime error, 2 usage error.
`

type options struct {
	verbose, noNotify, json bool
	format                  watch.Format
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

	var cfg config.Config
	if cmd != "help" && cmd != "version" {
		if cfg, err = config.Load(); err != nil {
			if cmd == "watch" {
				// Say so in the bar, not just on a stderr nobody reads.
				fmt.Fprintln(stdout, watch.ErrorLine(o.format, "config error, see camwatch -v watch"))
			}
			fmt.Fprintf(stderr, "camwatch: %v\n", err)
			return exitError
		}
	}

	switch cmd {
	case "help":
		fmt.Fprint(stdout, helpText)
	case "version":
		fmt.Fprintln(stdout, versionString())
	case "list":
		err = cmdList(ctx, stdout, cfg, o.json, logf)
	case "status":
		fmt.Fprintln(stdout, watch.Line(watch.Snapshot(ctx, cfg, logf), o.format))
	case "watch":
		err = cmdWatch(ctx, stdout, cfg, o, logf)
	case "menu":
		err = cmdMenu(ctx, cfg, logf)
	case "log":
		err = cmdLog(stdout, stderr, cfg)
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
		"status":  {"--format": true, "--plain": true},
		"watch":   {"--format": true, "--plain": true, "--no-notify": true},
		"menu":    {},
		"log":     {},
		"help":    {},
		"version": {},
	}
	type flag struct{ name, value string }
	var flags []flag
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-v" || a == "--verbose":
			o.verbose = true
		case a == "-h" || a == "--help":
			return "help", o, nil
		case a == "--version":
			return "version", o, nil
		case a == "--format":
			if i+1 >= len(args) {
				return "", o, errors.New("--format needs a value: i3blocks, plain, polybar or waybar")
			}
			i++
			flags = append(flags, flag{a, args[i]})
		case strings.HasPrefix(a, "--format="):
			flags = append(flags, flag{"--format", strings.TrimPrefix(a, "--format=")})
		case strings.HasPrefix(a, "-"):
			flags = append(flags, flag{name: a})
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
		if !allowed[cmd][f.name] {
			return "", o, fmt.Errorf("unknown option %q for %s", f.name, cmd)
		}
		switch f.name {
		case "--json":
			o.json = true
		case "--plain":
			o.format = watch.FormatPlain
		case "--format":
			var ok bool
			if o.format, ok = watch.ParseFormat(f.value); !ok {
				return "", o, fmt.Errorf("unknown format %q: use i3blocks, plain, polybar or waybar", f.value)
			}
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
	Trust    string `json:"trust"` // kernel, self-reported or hidden
	Verified bool   `json:"verified"`
	Hidden   bool   `json:"hidden,omitempty"`
	Expected *bool  `json:"expected,omitempty"` // only with expect rules
}

func trust(u watch.User) string {
	switch {
	case u.Hidden:
		return "hidden"
	case !u.Verified:
		return "self-reported"
	}
	return "kernel"
}

func cmdList(ctx context.Context, w io.Writer, cfg config.Config, asJSON bool, logf func(string, ...any)) error {
	users := watch.Snapshot(ctx, cfg, logf)
	if asJSON {
		entries := make([]listEntry, 0, len(users))
		for _, u := range users {
			e := listEntry{
				Kind: u.Kind.String(), Name: u.Name, PID: u.Proc.PID, Exe: u.Proc.Exe,
				Via: u.Via, Source: u.Source, Trust: trust(u), Verified: u.Verified, Hidden: u.Hidden,
			}
			if cfg.HasRules() {
				expected := !u.Unexpected
				e.Expected = &expected
			}
			entries = append(entries, e)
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
		var notes []string
		if !u.Verified && !u.Hidden {
			notes = append(notes, "self-reported")
		}
		if u.Unexpected && !u.Hidden {
			notes = append(notes, "not expected")
		}
		if len(notes) > 0 {
			via += "  (" + strings.Join(notes, ", ") + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", u.Kind, pid, watch.Clean(u.Name, 32), via)
	}
	return tw.Flush()
}

func cmdWatch(ctx context.Context, w io.Writer, cfg config.Config, o options, logf func(string, ...any)) error {
	opts := watch.Options{Format: o.format, Config: cfg, Out: w, Clicks: os.Stdin, Logf: logf}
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
func cmdMenu(ctx context.Context, cfg config.Config, logf func(string, ...any)) error {
	users := watch.Snapshot(ctx, cfg, logf)
	if len(users) == 0 {
		desktop.Notify(desktop.Notification{
			Summary: "Camera, microphone and screen idle", Icon: "camera-web", Urgency: "low",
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
		back, err := details(users[i], cfg)
		if !back {
			return ignoreCancel(err)
		}
	}
}

// details shows one user. It returns back=true when "back" was chosen.
func details(u watch.User, cfg config.Config) (back bool, err error) {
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
	if cfg.HasRules() && !u.Hidden {
		if u.Unexpected {
			add("rules", "not expected")
		} else {
			add("rules", "expected")
		}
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

// cmdLog prints the access log.
func cmdLog(stdout, stderr io.Writer, cfg config.Config) error {
	if cfg.Log == "" {
		fmt.Fprintf(stderr, "camwatch: the access log is off (log = off in %s)\n", cfg.Path)
		return nil
	}
	b, err := watch.ReadLog(cfg.Log)
	if errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "camwatch: no access log yet; camwatch watch writes it to %s\n", cfg.Log)
		return nil
	}
	if err != nil {
		return err
	}
	_, err = stdout.Write(b)
	return err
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
