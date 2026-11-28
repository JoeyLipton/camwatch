package watch

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// logMax is the size at which the access log is rotated to <log>.1.
const logMax = 1 << 20

// accessLog records every start and stop, one line each:
//
//	2026-11-28T16:41:07-05:00 on  camera chromium pid=270636 exe=/usr/lib/chromium/chromium via=/dev/video0 trust=kernel
//	2026-11-28T16:41:12-05:00 off camera chromium pid=270636 exe=/usr/lib/chromium/chromium via=/dev/video0 trust=kernel
//
// The file is private (0600). Only one watcher writes at a time: the one
// holding a lock on <log>.lock. Any other just skips logging, and takes
// over once the first one exits.
type accessLog struct {
	path  string
	rules bool // add expected=yes|no
	lock  *os.File
	logf  func(string, ...any)
}

// record writes what changed between prev and cur.
func (l *accessLog) record(now time.Time, prev, cur []User) {
	var lines []string
	for _, u := range cur {
		if !containsUser(prev, u) {
			lines = append(lines, l.line(now, "on ", u))
		}
	}
	for _, u := range prev {
		if !containsUser(cur, u) {
			lines = append(lines, l.line(now, "off", u))
		}
	}
	if len(lines) == 0 {
		return
	}
	if err := l.write(strings.Join(lines, "")); err != nil {
		l.logf("access log: %v", err)
	}
}

func containsUser(users []User, u User) bool {
	for _, v := range users {
		if v.Kind == u.Kind && v.Name == u.Name && v.Proc.PID == u.Proc.PID && v.Hidden == u.Hidden && v.Via == u.Via {
			return true
		}
	}
	return false
}

func (l *accessLog) line(now time.Time, event string, u User) string {
	fields := []string{now.Format(time.RFC3339), event, u.Kind.String(), logValue(Clean(u.Name, 64))}
	if u.Proc.PID > 0 {
		fields = append(fields, "pid="+strconv.Itoa(u.Proc.PID))
	}
	if u.Proc.Exe != "" {
		fields = append(fields, "exe="+logValue(u.Proc.Exe))
	}
	fields = append(fields, "via="+logValue(u.Via))
	if u.Source != "" {
		fields = append(fields, "source="+logValue(u.Source))
	}
	trust := "kernel"
	switch {
	case u.Hidden:
		trust = "hidden"
	case !u.Verified:
		trust = "self-reported"
	}
	fields = append(fields, "trust="+trust)
	if l.rules {
		expected := "yes"
		if u.Unexpected {
			expected = "no"
		}
		fields = append(fields, "expected="+expected)
	}
	return strings.Join(fields, " ") + "\n"
}

// logValue quotes a value that would otherwise not read back as one field.
func logValue(s string) string {
	if s == "" || strings.ContainsAny(s, " \t\"=\\") || strings.IndexFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) >= 0 {
		return strconv.Quote(s)
	}
	return s
}

var errNotWriter = errors.New("another camwatch is writing the log")

func (l *accessLog) write(text string) error {
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	if err := l.acquire(); err != nil {
		if errors.Is(err, errNotWriter) {
			return nil
		}
		return err
	}
	if st, err := os.Stat(l.path); err == nil && st.Size() >= logMax {
		if err := os.Rename(l.path, l.path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(text)
	return cmp.Or(err, f.Close())
}

// acquire takes the writer's lock, once; it is held until the process exits.
func (l *accessLog) acquire() error {
	if l.lock != nil {
		return nil
	}
	f, err := os.OpenFile(l.path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return errNotWriter
		}
		return fmt.Errorf("lock: %w", err)
	}
	l.lock = f
	return nil
}

// ReadLog returns the access log at path, older rotated lines first.
func ReadLog(path string) ([]byte, error) {
	old, errOld := os.ReadFile(path + ".1")
	cur, errCur := os.ReadFile(path)
	if errors.Is(errOld, os.ErrNotExist) && errors.Is(errCur, os.ErrNotExist) {
		return nil, os.ErrNotExist
	}
	for _, err := range []error{errOld, errCur} {
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	return append(old, cur...), nil
}
