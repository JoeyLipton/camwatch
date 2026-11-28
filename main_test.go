package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joeylipton/camwatch/internal/config"
	"github.com/joeylipton/camwatch/internal/proc"
	"github.com/joeylipton/camwatch/internal/watch"
)

func TestParse(t *testing.T) {
	cases := []struct {
		args    []string
		cmd     string
		o       options
		wantErr string
	}{
		{nil, "list", options{}, ""},
		{[]string{"-v"}, "list", options{verbose: true}, ""},
		{[]string{"list", "--json"}, "list", options{json: true}, ""},
		{[]string{"--plain", "watch", "-v", "--no-notify"}, "watch", options{format: watch.FormatPlain, noNotify: true, verbose: true}, ""},
		{[]string{"status", "--plain"}, "status", options{format: watch.FormatPlain}, ""},
		{[]string{"status", "--format", "waybar"}, "status", options{format: watch.FormatWaybar}, ""},
		{[]string{"--format=polybar", "watch"}, "watch", options{format: watch.FormatPolybar}, ""},
		{[]string{"watch", "--format", "i3blocks"}, "watch", options{format: watch.FormatI3blocks}, ""},
		{[]string{"status", "--format", "tmux"}, "", options{}, "unknown format"},
		{[]string{"status", "--format"}, "", options{}, "needs a value"},
		{[]string{"list", "--format", "plain"}, "", options{}, "unknown option"},
		{[]string{"menu"}, "menu", options{}, ""},
		{[]string{"log"}, "log", options{}, ""},
		{[]string{"check"}, "check", options{}, ""},
		{[]string{"watch", "--help"}, "help", options{}, ""},
		{[]string{"--version"}, "version", options{}, ""},
		{[]string{"bogus"}, "", options{}, "unknown command"},
		{[]string{"list", "extra"}, "", options{}, "unexpected argument"},
		{[]string{"status", "--json"}, "", options{}, "unknown option"},
		{[]string{"--frobnicate"}, "", options{}, "unknown option"},
	}
	for _, c := range cases {
		cmd, o, err := parse(c.args)
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("parse(%q) error = %v, want %q", c.args, err, c.wantErr)
			}
			continue
		}
		if err != nil || cmd != c.cmd || o != c.o {
			t.Errorf("parse(%q) = %q %+v %v, want %q %+v", c.args, cmd, o, err, c.cmd, c.o)
		}
	}
}

func TestRunExitCodes(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"help"}, &out, &errb); code != exitOK || !strings.Contains(out.String(), "interval=persist") {
		t.Errorf("help: code %d, out %q", code, out.String())
	}
	out.Reset()
	if code := run([]string{"version"}, &out, &errb); code != exitOK || !strings.HasPrefix(out.String(), "camwatch ") {
		t.Errorf("version: code %d, out %q", code, out.String())
	}
	errb.Reset()
	if code := run([]string{"nope"}, &out, &errb); code != exitUsage || !strings.Contains(errb.String(), "camwatch help") {
		t.Errorf("bad usage: code %d, stderr %q", code, errb.String())
	}
}

func TestLogCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "config"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	var out, errb bytes.Buffer
	if code := run([]string{"log"}, &out, &errb); code != exitOK || out.Len() != 0 || !strings.Contains(errb.String(), "no access log yet") {
		t.Errorf("no log: code %d, out %q, err %q", code, out.String(), errb.String())
	}
	log := filepath.Join(dir, "state", "camwatch", "access.log")
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, []byte("a line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if code := run([]string{"log"}, &out, &errb); code != exitOK || out.String() != "a line\n" {
		t.Errorf("log: code %d, out %q", code, out.String())
	}
}

func TestConfigErrorIsReported(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "camwatch"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "camwatch", "config"), []byte("notify = sometimes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, errb bytes.Buffer
	// watch shows the problem in the bar before exiting.
	code := run([]string{"watch", "--plain"}, &out, &errb)
	if code != exitError || !strings.HasPrefix(out.String(), "camwatch: config error") || !strings.Contains(errb.String(), "config:1:") {
		t.Errorf("code %d, out %q, err %q", code, out.String(), errb.String())
	}
}

func TestCheck(t *testing.T) {
	cfg, err := config.Parse(strings.NewReader("expect = firefox\nexpect camera = /opt/zoom/zoom\nexpect mic = discord\n"), "/c/config")
	if err != nil {
		t.Fatal(err)
	}
	procs := []proc.Process{
		{Name: "firefox", Exe: "/usr/lib/firefox/firefox", SystemExe: true},
		{Name: "firefox", Exe: "/usr/lib/firefox/firefox", SystemExe: true},
		{Name: "firefox", Exe: "/home/me/.cache/x/firefox"},
		{Name: "zoom", Exe: "/opt/zoom/zoom"},
	}
	var out bytes.Buffer
	cmdCheck(&out, cfg, procs)
	for _, want := range []string{
		"Config file: /c/config",
		"expect firefox (camera, mic and screen)\n  matches /usr/lib/firefox/firefox (2 processes)\n" +
			"  won't match /home/me/.cache/x/firefox, because it isn't installed system-wide.",
		"expect /opt/zoom/zoom (camera)\n  matches /opt/zoom/zoom (1 process)",
		"expect discord (mic)\n  nothing running matches it right now",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("check output lacks %q:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), ";") {
		t.Error("check output uses a semicolon")
	}
}
