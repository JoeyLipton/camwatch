// camwatch shows who is using your camera and microphone: a status-bar
// light for i3blocks, a rofi menu and a scriptable CLI.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"slices"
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

const helpText = `camwatch - see who is using your camera, microphone and screen

Usage:
  camwatch [-v] [command] [options]

Commands:
  list [--json]      Show what is using the camera, mic or screen right now.
                     This is the default. It prints nothing if all are idle.
  status [--format F]
                     Print the status bar line once.
  watch [--format F] [--no-notify]
                     Keep running for a status bar. Prints a new line and
                     sends a notification whenever something changes, and
                     writes it all to the access log.
  menu               Open a menu with the details, and an option to stop
                     a program. Uses rofi, fuzzel, wofi or dmenu.
  check              Show your settings and which running programs each
                     expect rule matches.
  log                Print the access log.
  version            Show the version.
  help               Show this help.

Options:
  -v, --verbose      Explain what camwatch is doing, on stderr.
  --format F         The status bar line format: i3blocks (the default),
                     plain, polybar or waybar.
  --plain            Same as --format plain.
  --no-notify        Don't send notifications.
  --json             Print the list as JSON.

Settings go in ~/.config/camwatch/config, and they are all optional:
  expect = firefox zoom    Programs you expect. Anything else gets an
                           urgent notification.
  expect mic = discord     Expect a program for just one of camera, mic
                           or screen.
  notify = all             Or "unexpected" for only the urgent ones, or "none".
  log = off                Or a path. The default is
                           ~/.local/state/camwatch/access.log
  menu = fuzzel            Pick the menu program instead of the first found.
"man camwatch" has more.

For i3blocks:
  [camwatch]
  command=~/.local/bin/camwatch watch
  interval=persist

Exit codes: 0 means success, 1 an error, 2 a mistake in the command.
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
		cfg, err = config.Load()
		desktop.Menu = cfg.Menu
		if err != nil {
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
	case "check":
		cmdCheck(stdout, cfg, proc.List())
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
		"check":   {},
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

	title := watch.Describe(u)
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

// cmdCheck shows the settings, and which running programs each expect
// rule matches, so it's easy to see why something counts as unexpected.
func cmdCheck(w io.Writer, cfg config.Config, procs []proc.Process) {
	if cfg.Path == "" {
		fmt.Fprintf(w, "There is no config file at %s, so camwatch uses the defaults.\n\n", config.DefaultPath())
	} else {
		fmt.Fprintf(w, "Config file: %s\n\n", cfg.Path)
	}
	fmt.Fprintf(w, "Notifications: %s\n", [...]string{"all", "unexpected", "none"}[cfg.Notify])
	logPath := cmp.Or(cfg.Log, "off")
	fmt.Fprintf(w, "Access log:    %s\n", logPath)
	if name, path, err := desktop.FindMenu(); err != nil {
		fmt.Fprintf(w, "Menu:          %v\n", err)
	} else {
		fmt.Fprintf(w, "Menu:          %s (%s)\n", name, path)
	}
	if len(cfg.Rules) == 0 {
		fmt.Fprintln(w, "\nThere are no expect rules, so nothing counts as unexpected.")
		return
	}
	for _, r := range cfg.Rules {
		kinds := "camera, mic and screen"
		if len(r.Kinds) == 1 {
			kinds = r.Kinds[0].String()
		}
		fmt.Fprintf(w, "\nexpect %s (%s)\n", r.Program, kinds)
		matches, lookalikes := map[string]int{}, map[string]int{}
		for _, p := range procs {
			switch {
			case p.Exe == "":
			case config.Matches(r.Program, p.Name, p.Exe, p.SystemExe):
				matches[p.Exe]++
			case !filepath.IsAbs(r.Program) && p.Name == r.Program:
				lookalikes[p.Exe]++
			}
		}
		for _, exe := range sortedKeys(matches) {
			fmt.Fprintf(w, "  matches %s (%s)\n", watch.Clean(exe, 200), count(matches[exe]))
		}
		for _, exe := range sortedKeys(lookalikes) {
			fmt.Fprintf(w, "  won't match %s, because it isn't installed system-wide.\n", watch.Clean(exe, 200))
			fmt.Fprintf(w, "  To expect it, use its full path.\n")
		}
		if len(matches)+len(lookalikes) == 0 {
			fmt.Fprintln(w, "  nothing running matches it right now")
		}
	}
}

func sortedKeys(m map[string]int) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func count(n int) string {
	if n == 1 {
		return "1 process"
	}
	return strconv.Itoa(n) + " processes"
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
