package yamldiff

import (
	"strings"
)

type segmentKind int

const (
	segMap segmentKind = iota
	segIndex
	segMatch
)

// Segment is one path component.
type Segment struct {
	Kind   segmentKind
	Key    string // segMap: semantic map key
	Index  int    // segIndex
	Field  string // segMatch: list matching key field name
	Value  string // segMatch: rendered identity value
	Masked bool   // segMatch: identity value was redacted because Field is sensitive
}

// Path is a location in a YAML document using the notation required by the
// task, e.g. spec.containers[name=web].image or ['a.b'][2].
type Path struct {
	segs []Segment
}

// Map appends a mapping-key segment.
func (p Path) Map(key string) Path {
	p.segs = append(append([]Segment(nil), p.segs...), Segment{Kind: segMap, Key: key})
	return p
}

// Index appends a positional index segment ([2]).
func (p Path) Index(i int) Path {
	p.segs = append(append([]Segment(nil), p.segs...), Segment{Kind: segIndex, Index: i})
	return p
}

// Match appends a key-matched list segment ([field=value]). If mask is true
// the identity value is rendered as <redacted> (used when the matching key
// field itself is sensitive).
func (p Path) Match(field, value string, mask bool) Path {
	if mask {
		value = redacted
	}
	p.segs = append(append([]Segment(nil), p.segs...),
		Segment{Kind: segMatch, Field: field, Value: value, Masked: mask})
	return p
}

// PatternPath returns the dotted map-key path used for key-rule pattern
// matching; index and match segments are ignored ("模式忽略下标").
func (p Path) PatternPath() string {
	var parts []string
	for _, s := range p.segs {
		if s.Kind == segMap {
			parts = append(parts, s.Key)
		}
	}
	return strings.Join(parts, ".")
}

// HasSensitiveKey reports whether any mapping-key segment is a sensitive
// key name.
func (p Path) HasSensitiveKey() bool {
	for _, s := range p.segs {
		if s.Kind == segMap && IsSensitiveKey(s.Key) {
			return true
		}
	}
	return false
}

// String renders the path. Empty path (the document root) renders as "".
func (p Path) String() string {
	var b strings.Builder
	for _, s := range p.segs {
		switch s.Kind {
		case segMap:
			if b.Len() == 0 {
				b.WriteString(mapKeyToken(s.Key))
			} else if simpleMapKey(s.Key) {
				b.WriteByte('.')
				b.WriteString(s.Key)
			} else {
				b.WriteString(mapKeyBracket(s.Key))
			}
		case segIndex:
			b.WriteByte('[')
			b.WriteString(itoa(s.Index))
			b.WriteByte(']')
		case segMatch:
			b.WriteString(matchToken(s))
		}
	}
	return b.String()
}

func simpleMapKey(key string) bool {
	if key == "" {
		return false
	}
	for _, r := range key {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_':
		default:
			return false
		}
	}
	return true
}

// mapKeyToken renders the first map segment, which may be a bare key or a
// bracket form.
func mapKeyToken(key string) string {
	if simpleMapKey(key) {
		return key
	}
	return mapKeyBracket(key)
}

// mapKeyBracket renders a key containing '.', '[' , ']' or whitespace (or
// otherwise non-simple characters) as ['...'].
func mapKeyBracket(key string) string {
	var b strings.Builder
	b.WriteString("['")
	for _, r := range key {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			b.WriteString(`\'`)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteString("']")
	return b.String()
}

func matchToken(s Segment) string {
	var b strings.Builder
	b.WriteByte('[')
	b.WriteString(s.Field)
	b.WriteByte('=')
	if s.Masked || simpleMatchValue(s.Value) {
		b.WriteString(s.Value)
	} else {
		b.WriteByte('\'')
		b.WriteString(escapeSingleQuoted(s.Value))
		b.WriteByte('\'')
	}
	b.WriteByte(']')
	return b.String()
}

func simpleMatchValue(v string) bool {
	if v == "" || v == redacted {
		return true
	}
	for _, r := range v {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.', r == '/', r == ':':
		default:
			return false
		}
	}
	return true
}

func escapeSingleQuoted(s string) string {
	return strings.NewReplacer(`\`, `\\`, `'`, `\'`, "\n", `\n`, "\t", `\t`).Replace(s)
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var buf [20]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		buf[pos] = '-'
	}
	return string(buf[pos:])
}

// keyPathText returns the semantic identity text of a mapping key node.
func keyPathText(k *Node) string {
	if k == nil || k.V == nil {
		return ""
	}
	v := k.V
	if v.Type == TypeString {
		return v.Str
	}
	return v.Display()
}
