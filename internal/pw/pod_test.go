package pw

import (
	"strings"
	"testing"
)

func TestPodRoundTrip(t *testing.T) {
	// Strings of every length around the 8-byte padding boundary.
	strs := []string{"", "a", "1234567", "12345678", "123456789", strings.Repeat("x", 300)}
	var w builder
	w.begin()
	w.Int(-7)
	w.ID(0xffffffff)
	w.Long(-1 << 40)
	for _, s := range strs {
		w.String(s)
	}
	w.None()
	w.begin()
	w.Int(42)
	w.end()
	w.Dict("k1", "v1", "media.class", "Stream/Input/Audio")
	w.end()

	if len(w.b)%8 != 0 {
		t.Fatalf("message is %d bytes, want a multiple of 8", len(w.b))
	}
	p := parseStruct(w.b)
	if got := p.Int(); got != -7 {
		t.Errorf("Int = %d", got)
	}
	if got := p.ID(); got != 0xffffffff {
		t.Errorf("ID = %#x", got)
	}
	if got := p.Long(); got != -1<<40 {
		t.Errorf("Long = %d", got)
	}
	for _, want := range strs {
		if got := p.Str(); got != want {
			t.Errorf("Str = %q, want %q", got, want)
		}
	}
	if got := p.Str(); got != "" {
		t.Errorf("None as Str = %q, want empty", got)
	}
	if got := p.Struct().Int(); got != 42 {
		t.Errorf("nested Int = %d", got)
	}
	d := p.Dict()
	if d["k1"] != "v1" || d["media.class"] != "Stream/Input/Audio" || len(d) != 2 {
		t.Errorf("Dict = %v", d)
	}
	if p.err != nil {
		t.Fatalf("err = %v", p.err)
	}
	// Reading past the end is an error, not a panic.
	p.Int()
	if p.err == nil {
		t.Error("read past end: no error")
	}
}

func TestParserTypeMismatchIsSticky(t *testing.T) {
	var w builder
	w.begin()
	w.String("not an int")
	w.Int(1)
	w.end()
	p := parseStruct(w.b)
	if p.Int(); p.err == nil {
		t.Fatal("Int on a String: no error")
	}
	if got := p.Int(); got != 0 {
		t.Errorf("read after error = %d, want 0", got)
	}
}

func TestDictNone(t *testing.T) {
	var w builder
	w.begin()
	w.None()
	w.Int(5)
	w.end()
	p := parseStruct(w.b)
	if d := p.Dict(); d == nil || len(d) != 0 {
		t.Errorf("None dict = %v, want empty", d)
	}
	if p.Int() != 5 || p.err != nil {
		t.Errorf("value after None dict: err %v", p.err)
	}
}

// FuzzParse feeds arbitrary bytes to every reader: none may panic.
func FuzzParse(f *testing.F) {
	var w builder
	w.begin()
	w.Int(1)
	w.String("PipeWire:Interface:Node")
	w.Dict("a", "b")
	w.Long(3)
	w.end()
	f.Add(w.b)
	f.Add(w.b[:len(w.b)-3])
	f.Add([]byte{0xff, 0xff, 0xff, 0x7f, 14, 0, 0, 0})
	f.Fuzz(func(t *testing.T, b []byte) {
		p := parseStruct(b)
		p.Int()
		p.Str()
		p.Dict()
		p.Long()
		p.Struct().Dict()
		p.Skip()
	})
}

func TestTruncatedMessagesNeverPanic(t *testing.T) {
	var w builder
	w.begin()
	w.Int(1)
	w.Int(0)
	w.String(typeNode)
	w.Int(3)
	w.Dict("media.class", "Stream/Input/Audio", "client.id", "30")
	w.end()
	s := newSession(nil)
	for i := range len(w.b) {
		// Must not panic; must not record a half-parsed global.
		_ = s.registryEvent(registryEventGlobal, parseStruct(w.b[:i]))
	}
	if len(s.nodes) != 0 {
		t.Errorf("truncated globals recorded: %v", s.nodes)
	}
}
