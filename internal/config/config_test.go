package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joeylipton/camwatch/internal/dev"
)

func parse(t *testing.T, text string) Config {
	t.Helper()
	c, err := Parse(strings.NewReader(text), "config")
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return c
}

func TestParse(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	c := parse(t, `
# comment
expect = firefox, chromium   # trailing comment
expect mic = discord
expect camera = "/home/me/Apps/Zoom Workplace.AppImage" ~/bin/cam
notify = unexpected
log = ~/camwatch.log
`)
	if c.Notify != NotifyUnexpected || c.Log != "/home/me/camwatch.log" || !c.HasRules() {
		t.Errorf("config = %+v", c)
	}
	cases := []struct {
		kind      dev.Kind
		name, exe string
		system    bool
		want      bool
	}{
		{dev.Mic, "firefox", "/usr/lib/firefox/firefox", true, true},
		{dev.Screen, "chromium", "/usr/lib/chromium/chromium", true, true},
		{dev.Mic, "discord", "/opt/discord/Discord", true, true},
		{dev.Cam, "discord", "/opt/discord/Discord", true, false}, // mic only
		// A bare name never matches a program the user could have planted.
		{dev.Mic, "firefox", "/home/me/.cache/x/firefox", false, false},
		// A path matches exactly, wherever it is.
		{dev.Cam, "Zoom Workplace.AppImage", "/home/me/Apps/Zoom Workplace.AppImage", false, true},
		{dev.Cam, "cam", "/home/me/bin/cam", false, true},
		{dev.Cam, "cam", "/home/me/bin/cam2", false, false},
	}
	for _, tc := range cases {
		if got := c.Expected(tc.kind, tc.name, tc.exe, tc.system); got != tc.want {
			t.Errorf("Expected(%v, %q, %q, %v) = %v, want %v", tc.kind, tc.name, tc.exe, tc.system, got, tc.want)
		}
	}
}

func TestDefaults(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	c := parse(t, "")
	if c.Notify != NotifyAll || c.Log != "/state/camwatch/access.log" || c.HasRules() {
		t.Errorf("defaults = %+v", c)
	}
	if c := parse(t, "log = off"); c.Log != "" {
		t.Errorf("log = off left %q", c.Log)
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"expect":                   "setting = value",
		"expect speaker = x":       "unknown kind",
		"expect mic camera = x":    "expect [camera|mic|screen]",
		"notify = sometimes":       "not all, unexpected or none",
		"notify = all none":        "one value",
		"log = relative.log":       "absolute path",
		"colour = red":             "unknown setting",
		`expect = "unterminated`:   "unterminated quote",
		"expect = bin/firefox":     "full path",
		"\n\nexpect = = firefox\n": "config:3:",
	}
	for text, want := range cases {
		_, err := Parse(strings.NewReader(text), "config")
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v, want an error containing %q", text, err, want)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	c, err := Load()
	if err != nil || c.Path != "" || c.HasRules() {
		t.Fatalf("Load without a file = %+v, %v", c, err)
	}
	path := filepath.Join(dir, "camwatch", "config")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("expect = firefox\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if c, err := Load(); err != nil || c.Path != path || !c.HasRules() {
		t.Errorf("Load = %+v, %v", c, err)
	}
}

func TestRulesAndMenu(t *testing.T) {
	c := parse(t, "expect = a b\nexpect mic = /x/c\nmenu = fuzzel\n")
	if len(c.Rules) != 3 || c.Rules[0].Kinds != nil || c.Rules[2].Program != "/x/c" || c.Rules[2].Kinds[0] != dev.Mic || c.Menu != "fuzzel" {
		t.Errorf("rules %+v, menu %q", c.Rules, c.Menu)
	}
	if _, err := Parse(strings.NewReader("menu = bemenu"), "c"); err == nil {
		t.Error("menu = bemenu accepted")
	}
}
