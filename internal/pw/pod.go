package pw

import (
	"encoding/binary"
	"errors"
	"math"
)

// POD ("plain old data") is the self-describing format every PipeWire
// message body is written in (spa/pod/pod.h). Each value has an 8-byte
// header, {size uint32, type uint32}, followed by size bytes of body padded
// to a multiple of 8. A Struct's body is a sequence of such values.
//
// Only the types the registry, client and node interfaces use are handled.

// POD type numbers (spa/utils/type.h).
const (
	podNone   = 1
	podBool   = 2
	podID     = 3
	podInt    = 4
	podLong   = 5
	podString = 8
	podStruct = 14
)

var le = binary.LittleEndian

var errMalformed = errors.New("pipewire: malformed message")

func pad8(n int) int { return (n + 7) &^ 7 }

// builder writes a POD value. Nested structs are written with begin/end.
type builder struct {
	b     []byte
	stack []int // offsets of open struct headers
}

func (w *builder) header(size, typ uint32) {
	w.b = le.AppendUint32(w.b, size)
	w.b = le.AppendUint32(w.b, typ)
}

func (w *builder) pad() {
	for len(w.b)%8 != 0 {
		w.b = append(w.b, 0)
	}
}

func (w *builder) Int(v int32) {
	w.header(4, podInt)
	w.b = le.AppendUint32(w.b, uint32(v))
	w.pad()
}

func (w *builder) ID(v uint32) {
	w.header(4, podID)
	w.b = le.AppendUint32(w.b, v)
	w.pad()
}

func (w *builder) Long(v int64) {
	w.header(8, podLong)
	w.b = le.AppendUint64(w.b, uint64(v))
}

func (w *builder) String(s string) {
	w.header(uint32(len(s)+1), podString)
	w.b = append(w.b, s...)
	w.b = append(w.b, 0)
	w.pad()
}

func (w *builder) None() { w.header(0, podNone) }

// begin opens a Struct; end closes the most recently opened one.
func (w *builder) begin() {
	w.stack = append(w.stack, len(w.b))
	w.header(0, podStruct)
}

func (w *builder) end() {
	at := w.stack[len(w.stack)-1]
	w.stack = w.stack[:len(w.stack)-1]
	le.PutUint32(w.b[at:], uint32(len(w.b)-at-8))
}

// Dict writes a spa_dict: Struct(Int n, String key, String value, ...).
// Keys are written in the order given so messages are deterministic.
func (w *builder) Dict(kv ...string) {
	w.begin()
	w.Int(int32(len(kv) / 2))
	for _, s := range kv {
		w.String(s)
	}
	w.end()
}

// parser reads the values of one Struct in order. Errors are sticky: after
// the first one every read returns a zero value, and err reports it. Reads
// never panic on short or hostile input.
type parser struct {
	b   []byte
	err error
}

// parseStruct returns a parser over the body of the Struct at the start of b.
// Trailing bytes after the Struct (message footers) are ignored.
func parseStruct(b []byte) *parser {
	typ, body, _, ok := splitPod(b)
	if !ok || typ != podStruct {
		return &parser{err: errMalformed}
	}
	return &parser{b: body}
}

// splitPod splits the first POD in b into its type, body and the bytes after
// its padding.
func splitPod(b []byte) (typ uint32, body, rest []byte, ok bool) {
	if len(b) < 8 {
		return 0, nil, nil, false
	}
	size := int(le.Uint32(b))
	typ = le.Uint32(b[4:])
	if size < 0 || size > len(b)-8 {
		return 0, nil, nil, false
	}
	body = b[8 : 8+size]
	end := 8 + pad8(size)
	if end > len(b) {
		end = len(b)
	}
	return typ, body, b[end:], true
}

func (p *parser) next() (typ uint32, body []byte) {
	if p.err != nil {
		return 0, nil
	}
	typ, body, rest, ok := splitPod(p.b)
	if !ok {
		p.err = errMalformed
		return 0, nil
	}
	p.b = rest
	return typ, body
}

func (p *parser) fail() { p.err = errMalformed }

// Int reads an Int. Id and Bool are accepted too: they share Int's layout.
func (p *parser) Int() int32 {
	typ, body := p.next()
	if p.err != nil {
		return 0
	}
	if (typ != podInt && typ != podID && typ != podBool) || len(body) < 4 {
		p.fail()
		return 0
	}
	return int32(le.Uint32(body))
}

// ID reads an Id (or an Int, which some marshallers use interchangeably).
func (p *parser) ID() uint32 { return uint32(p.Int()) }

func (p *parser) Long() int64 {
	typ, body := p.next()
	if p.err != nil {
		return 0
	}
	if typ != podLong || len(body) < 8 {
		p.fail()
		return 0
	}
	return int64(le.Uint64(body))
}

// Str reads a String; None (a NULL string) reads as "".
func (p *parser) Str() string {
	typ, body := p.next()
	if p.err != nil {
		return ""
	}
	switch {
	case typ == podNone:
		return ""
	case typ != podString || len(body) == 0:
		p.fail()
		return ""
	}
	// The body is NUL-terminated; anything after the first NUL is padding.
	for i, c := range body {
		if c == 0 {
			return string(body[:i])
		}
	}
	return string(body)
}

// Struct reads a nested Struct and returns a parser over it.
func (p *parser) Struct() *parser {
	typ, body := p.next()
	if p.err != nil {
		return &parser{err: p.err}
	}
	if typ != podStruct {
		p.fail()
		return &parser{err: p.err}
	}
	return &parser{b: body}
}

// Skip reads and discards one value of any type.
func (p *parser) Skip() { p.next() }

// Dict reads a spa_dict written as Struct(Int n, String k, String v, ...).
// A NULL dict (None) reads as empty; a malformed item ends the dict early.
func (p *parser) Dict() map[string]string {
	if p.err != nil {
		return nil
	}
	if typ, _, _, ok := splitPod(p.b); ok && typ == podNone {
		p.next()
		return map[string]string{}
	}
	s := p.Struct()
	n := s.Int()
	if s.err != nil || n < 0 {
		p.fail()
		return nil
	}
	// Bound the allocation by what the bytes could hold (two PODs per item).
	n = int32(min(int(n), len(s.b)/32+1, math.MaxInt16))
	m := make(map[string]string, n)
	for range n {
		k, v := s.Str(), s.Str()
		if s.err != nil {
			break
		}
		m[k] = v
	}
	return m
}
