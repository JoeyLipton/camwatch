// Package config reads camwatch's configuration file,
// $XDG_CONFIG_HOME/camwatch/config (~/.config/camwatch/config):
//
//	# Programs you expect to use the camera, microphone or screen.
//	expect = firefox chromium
//	expect mic = discord
//	expect camera = "/home/me/Apps/Zoom Workplace.AppImage"
//
//	# Which notifications to send: all, unexpected or none.
//	notify = all
//
//	# Where to log every start and stop, or off.
//	log = ~/.local/state/camwatch/access.log
//
// Every setting is optional, and so is the file.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joeylipton/camwatch/internal/dev"
)

// Notify says which notifications to send.
type Notify uint8

const (
	NotifyAll        Notify = iota // every start and stop
	NotifyUnexpected               // only programs that aren't expected starting
	NotifyNone
)

// Config is the configuration.
type Config struct {
	Path   string // the file it was read from; "" when there is none
	Notify Notify
	Log    string // the access log's path, or "" when logging is off
	Menu   string // the menu program to use, or "" to find one
	Rules  []Rule // the expect lines, as written

	expect map[dev.Kind][]string
}

// Rule is one expect line.
type Rule struct {
	Kinds   []dev.Kind // nil means every kind
	Program string
}

// Menus are the menu programs camwatch can use, in the order it looks for them.
var Menus = []string{"rofi", "fuzzel", "wofi", "dmenu"}

// DefaultPath is where the configuration file lives.
func DefaultPath() string {
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "camwatch", "config")
}

// DefaultLog is where the access log goes unless configured otherwise.
func DefaultLog() string {
	return filepath.Join(xdgDir("XDG_STATE_HOME", ".local/state"), "camwatch", "access.log")
}

func xdgDir(env, fallback string) string {
	if dir := os.Getenv(env); filepath.IsAbs(dir) {
		return dir
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, fallback)
}

// Default is the configuration without a file: no expectations, every
// notification, and the access log in its default place.
func Default() Config {
	return Config{Log: DefaultLog(), expect: map[dev.Kind][]string{}}
}

// Load reads the configuration file, if there is one.
func Load() (Config, error) {
	path := DefaultPath()
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Config{}, err
	}
	defer f.Close()
	return Parse(f, path)
}

// Parse reads a configuration from r; name is used in error messages.
func Parse(r io.Reader, name string) (Config, error) {
	c := Default()
	c.Path = name
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		if err := c.line(sc.Text()); err != nil {
			return Config{}, fmt.Errorf("%s:%d: %w", name, n, err)
		}
	}
	if err := sc.Err(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", name, err)
	}
	return c, nil
}

func (c *Config) line(text string) error {
	words, err := split(text)
	if err != nil || len(words) == 0 {
		return err
	}
	eq := slices.Index(words, "=")
	if eq < 1 {
		return errors.New(`expected "setting = value"`)
	}
	key, values := words[:eq], words[eq+1:]
	if slices.Contains(values, "=") {
		return errors.New(`more than one "="`)
	}
	switch key[0] {
	case "expect":
		kinds, only := dev.Kinds, []dev.Kind(nil)
		if len(key) == 2 {
			k, ok := dev.ParseKind(key[1])
			if !ok {
				return fmt.Errorf("unknown kind %q: use camera, mic or screen", key[1])
			}
			kinds, only = []dev.Kind{k}, []dev.Kind{k}
		} else if len(key) > 2 {
			return errors.New(`expected "expect [camera|mic|screen] = program..."`)
		}
		for _, v := range values {
			v = expandHome(v)
			if strings.Contains(v, "/") && !filepath.IsAbs(v) {
				return fmt.Errorf("%q: give a program's name or its full path", v)
			}
			for _, k := range kinds {
				c.expect[k] = append(c.expect[k], v)
			}
			c.Rules = append(c.Rules, Rule{Kinds: only, Program: v})
		}
		return nil
	case "menu":
		if len(key) != 1 || len(values) != 1 || !slices.Contains(Menus, values[0]) {
			return fmt.Errorf("menu: use one of %s", strings.Join(Menus, ", "))
		}
		c.Menu = values[0]
		return nil
	case "notify", "log":
		if len(key) != 1 || len(values) != 1 {
			return fmt.Errorf("expected %q = one value", key[0])
		}
		v := values[0]
		if key[0] == "log" {
			if v == "off" {
				c.Log = ""
			} else if v = expandHome(v); filepath.IsAbs(v) {
				c.Log = v
			} else {
				return fmt.Errorf("log: %q is not an absolute path or off", v)
			}
			return nil
		}
		switch v {
		case "all":
			c.Notify = NotifyAll
		case "unexpected":
			c.Notify = NotifyUnexpected
		case "none":
			c.Notify = NotifyNone
		default:
			return fmt.Errorf("notify: %q is not all, unexpected or none", v)
		}
		return nil
	}
	return fmt.Errorf("unknown setting %q", key[0])
}

// split breaks a line into words: "=" is a word of its own, commas and
// spaces separate words, double quotes keep spaces in, and # starts a
// comment.
func split(line string) ([]string, error) {
	var words []string
	var w strings.Builder
	inWord, quoted := false, false
	flush := func() {
		if inWord {
			words = append(words, w.String())
			w.Reset()
			inWord = false
		}
	}
	for _, r := range line {
		switch {
		case quoted && r == '"':
			quoted = false
		case quoted:
			w.WriteRune(r)
		case r == '"':
			quoted, inWord = true, true
		case r == '#':
			flush()
			return words, nil
		case r == '=':
			flush()
			words = append(words, "=")
		case r == ',' || r == ' ' || r == '\t':
			flush()
		default:
			w.WriteRune(r)
			inWord = true
		}
	}
	if quoted {
		return nil, errors.New("unterminated quote")
	}
	flush()
	return words, nil
}

func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

// HasRules reports whether any program is expected. Without rules camwatch
// has no opinion about who should use what.
func (c Config) HasRules() bool {
	for _, v := range c.expect {
		if len(v) > 0 {
			return true
		}
	}
	return false
}

// Expected reports whether a process is one the user expects to use kind.
// The caller only asks about processes the kernel vouches for.
//
// A full path matches the executable exactly. A bare name matches only a
// system executable (root-owned and not writable by others), so a program
// dropped into the home directory cannot pass itself off as one by name.
func (c Config) Expected(k dev.Kind, name, exe string, systemExe bool) bool {
	for _, e := range c.expect[k] {
		if Matches(e, name, exe, systemExe) {
			return true
		}
	}
	return false
}

// Matches reports whether the program in an expect rule matches a process.
func Matches(program, name, exe string, systemExe bool) bool {
	if filepath.IsAbs(program) {
		return program == exe
	}
	return program == name && systemExe
}
