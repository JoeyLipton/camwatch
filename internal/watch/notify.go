package watch

import (
	"slices"
	"strings"

	"github.com/joeylipton/camwatch/internal/config"
	"github.com/joeylipton/camwatch/internal/desktop"
	"github.com/joeylipton/camwatch/internal/dev"
)

// notes returns the notifications for a change from prev to cur: at most one
// per kind whose users changed, replacing that kind's previous one. Bodies
// are pango-escaped.
//
// Without expect rules, a program starting is a normal notification and one
// stopping a low one. With rules, expected programs are low and anything
// else (or a process camwatch cannot see) is critical, which daemons such
// as dunst keep on screen until dismissed. cfg.Notify can drop all but the
// critical ones, or everything.
func notes(prev, cur []User, cfg config.Config) []desktop.Notification {
	if cfg.Notify == config.NotifyNone {
		return nil
	}
	var out []desktop.Notification
	for _, k := range dev.Kinds {
		was, now := names(prev, k), names(cur, k)
		if slices.Equal(was, now) {
			continue
		}
		st := styles[k]
		n := desktop.Notification{Icon: st.icon, Tag: "camwatch-" + k.String()}
		if len(now) == 0 {
			if cfg.Notify == config.NotifyAll {
				n.Summary, n.Urgency, n.TimeoutMs = st.title+" off", "low", 3000
				n.Body = Escape(Clean(strings.Join(was, ", "), 128)) + " stopped"
				out = append(out, n)
			}
			continue
		}
		started, alarming := false, false
		var lines []string
		for _, u := range cur {
			if u.Kind != k {
				continue
			}
			lines = append(lines, Escape(Describe(u)))
			if !slices.Contains(was, u.Name) {
				started = true
				alarming = alarming || u.Hidden || u.Unexpected
			}
		}
		n.Summary, n.Body = st.title+" on", strings.Join(lines, "\n")
		switch {
		case alarming:
			n.Urgency = "critical"
			n.Summary = "Unexpected " + strings.ToLower(st.title) + " use"
		case cfg.Notify == config.NotifyUnexpected:
			continue
		case started && !cfg.HasRules():
			n.Urgency = "normal"
		default:
			n.Urgency = "low" // expected programs, or someone stopped
		}
		out = append(out, n)
	}
	return out
}
