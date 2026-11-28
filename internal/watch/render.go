package watch

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/joeylipton/camwatch/internal/dev"
)

// Format is how the status line is written.
type Format uint8

const (
	// FormatI3blocks is pango markup with FontAwesome glyphs (i3blocks
	// with markup=pango).
	FormatI3blocks Format = iota
	// FormatPlain is "[CAM] zoom [MIC] firefox +1".
	FormatPlain
	// FormatPolybar uses polybar's %{F#rrggbb} colour tags.
	FormatPolybar
	// FormatWaybar is a JSON object per line, for a custom module with
	// "return-type": "json".
	FormatWaybar
)

var formatNames = []string{"i3blocks", "plain", "polybar", "waybar"}

// ParseFormat reads a format name.
func ParseFormat(s string) (Format, bool) {
	i := slices.Index(formatNames, s)
	return Format(i), i >= 0
}

// style is how each kind looks.
type style struct {
	glyph, color, tag, title, icon string
}

var styles = map[dev.Kind]style{
	dev.Cam:    {"\uf03d", "#e53935", "CAM", "Camera", "camera-web"},                 // FontAwesome 4 video-camera
	dev.Mic:    {"\uf130", "#ffa726", "MIC", "Microphone", "audio-input-microphone"}, // microphone
	dev.Screen: {"\uf108", "#5294e2", "SCR", "Screen sharing", "video-display"},      // desktop
}

const maxName = 24 // runes of a process name shown in the bar

// names returns the distinct display names of one kind, in order.
func names(users []User, k dev.Kind) []string {
	var out []string
	for _, u := range users {
		if u.Kind == k && !slices.Contains(out, u.Name) {
			out = append(out, u.Name)
		}
	}
	return out
}

// label is a kind's text in the bar: its first user's name, and how many
// others there are.
func label(users []User, k dev.Kind) string {
	n := names(users, k)
	if len(n) == 0 {
		return ""
	}
	l := Clean(n[0], maxName)
	if len(n) > 1 {
		l += " +" + strconv.Itoa(len(n)-1)
	}
	return l
}

// Line is the status line. It is empty while nothing is live, which makes
// i3blocks, polybar and waybar hide the module.
func Line(users []User, f Format) string {
	if f == FormatWaybar {
		return waybar(users)
	}
	var parts []string
	for _, k := range dev.Kinds {
		l := label(users, k)
		if l == "" {
			continue
		}
		st := styles[k]
		switch f {
		case FormatPlain:
			parts = append(parts, "["+st.tag+"] "+l)
		case FormatPolybar:
			// Polybar has no escape for %{...} tags, and a name containing
			// one could add a click action that runs a command.
			l = strings.ReplaceAll(l, "%", "?")
			parts = append(parts, "%{F"+st.color+"}"+st.glyph+" "+l+"%{F-}")
		default:
			parts = append(parts, pango(st, l))
		}
	}
	if f == FormatPlain {
		return strings.Join(parts, " ")
	}
	return strings.Join(parts, "  ")
}

func pango(st style, label string) string {
	return `<span foreground="` + st.color + `">` + st.glyph + " " + Escape(label) + `</span>`
}

// waybar renders a custom module's JSON: pango text, a tooltip listing
// every user, and CSS classes for the kinds live (camera, mic, screen) and
// for unexpected or hidden users.
func waybar(users []User) string {
	out := struct {
		Text    string   `json:"text"`
		Tooltip string   `json:"tooltip"`
		Class   []string `json:"class"`
		Alt     string   `json:"alt"`
	}{Class: []string{}}
	var text, tips []string
	for _, k := range dev.Kinds {
		if l := label(users, k); l != "" {
			text = append(text, pango(styles[k], l))
			out.Class = append(out.Class, k.String())
			if out.Alt == "" {
				out.Alt = k.String()
			}
		}
	}
	for _, u := range users {
		tips = append(tips, Escape(styles[u.Kind].title+": "+Describe(u)))
		if u.Unexpected && !slices.Contains(out.Class, "unexpected") {
			out.Class = append(out.Class, "unexpected")
		}
		if u.Hidden && !slices.Contains(out.Class, "hidden") {
			out.Class = append(out.Class, "hidden")
		}
	}
	out.Text = strings.Join(text, "  ")
	out.Tooltip = strings.Join(tips, "\n")
	return compactJSON(out)
}

// compactJSON encodes v on one line, leaving <, > and & as they are: they
// are pango markup, and waybar reads the JSON, not a web page.
func compactJSON(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

// ErrorLine is a status line reporting that camwatch cannot run, so the
// problem shows in the bar rather than as a block that silently vanishes.
func ErrorLine(f Format, msg string) string {
	text := "camwatch: " + Clean(msg, 80)
	switch f {
	case FormatPlain:
		return text
	case FormatPolybar:
		return "%{F#e53935}" + strings.ReplaceAll(text, "%", "?") + "%{F-}"
	case FormatWaybar:
		return compactJSON(map[string]any{"text": Escape(text), "tooltip": Escape(text), "class": []string{"error"}})
	}
	return `<span foreground="#e53935">` + Escape(text) + `</span>`
}

// Clean makes a name safe to print on one line: control and format
// characters become '?' (a process name containing a newline would
// otherwise inject a line into the bar's or rofi's protocol, and a bidi
// override could disguise it), and it is cut to max runes. Invalid UTF-8
// arrives as U+FFFD, which is printable and safe.
func Clean(s string, max int) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == max {
			b.WriteString("…")
			break
		}
		if !unicode.IsPrint(r) {
			r = '?'
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

var markupEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// Escape escapes text for pango markup (i3blocks, waybar and dunst).
func Escape(s string) string { return markupEscaper.Replace(s) }

// Describe is a one-line account of u for notifications, menus and tooltips.
func Describe(u User) string {
	if u.Hidden {
		return "a process camwatch cannot see (root or another user) has " + u.Via + " open"
	}
	s := Clean(u.Name, 64)
	if u.Proc.PID > 0 {
		s += " · pid " + strconv.Itoa(u.Proc.PID)
	}
	if !u.Verified {
		s += " (self-reported)"
	}
	if u.Unexpected {
		s += " · not expected"
	}
	return s
}

// Row is a menu line for u.
func Row(u User) string {
	parts := []string{u.Kind.String(), Clean(u.Name, maxName)}
	if u.Proc.PID > 0 {
		parts = append(parts, "pid "+strconv.Itoa(u.Proc.PID))
	}
	parts = append(parts, Via(u))
	if !u.Verified && !u.Hidden {
		parts = append(parts, "self-reported")
	}
	if u.Unexpected && !u.Hidden {
		parts = append(parts, "not expected")
	}
	return strings.Join(parts, " · ")
}

// Via says how u reaches the device.
func Via(u User) string {
	if u.Source != "" {
		return fmt.Sprintf("%s (%s)", u.Via, Clean(u.Source, 48))
	}
	return u.Via
}
