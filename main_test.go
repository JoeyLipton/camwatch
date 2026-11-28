package main

import (
	"bytes"
	"strings"
	"testing"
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
		{[]string{"--plain", "watch", "-v", "--no-notify"}, "watch", options{plain: true, noNotify: true, verbose: true}, ""},
		{[]string{"status", "--plain"}, "status", options{plain: true}, ""},
		{[]string{"menu"}, "menu", options{}, ""},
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
