package yamldiff

import (
	"strings"
)

// flowParser parses one single-line flow sequence or mapping. It is a small
// recursive-descent parser over the subset grammar; all errors carry the
// absolute source line/column and never include source text.
type flowParser struct {
	s       string
	pos     int
	line    int
	baseCol int // 1-based column of s[0]
}

func parseFlow(text string, line, baseCol int) (*Node, error) {
	fp := &flowParser{s: text, line: line, baseCol: baseCol}
	fp.skipWS()
	n, err := fp.parseValue()
	if err != nil {
		return nil, err
	}
	fp.skipWS()
	if fp.pos != len(fp.s) {
		return nil, fp.errAt(fp.pos, "trailing-data", "unexpected trailing content in flow collection")
	}
	return n, nil
}

func (f *flowParser) col(offset int) int { return f.baseCol + offset }

func (f *flowParser) errAt(offset int, reason, msg string) *ParseError {
	return parseErrorf(f.line, f.col(offset), reason, "%s", msg)
}

func (f *flowParser) skipWS() {
	for f.pos < len(f.s) && (f.s[f.pos] == ' ' || f.s[f.pos] == '\t') {
		f.pos++
	}
}

func (f *flowParser) peek() byte {
	if f.pos >= len(f.s) {
		return 0
	}
	return f.s[f.pos]
}

func (f *flowParser) parseValue() (*Node, error) {
	f.skipWS()
	if f.pos >= len(f.s) {
		return nil, f.errAt(f.pos, "unexpected-end", "unexpected end of flow collection")
	}
	switch f.s[f.pos] {
	case '[':
		return f.parseSeq()
	case '{':
		return f.parseMap()
	case '"', '\'':
		return f.parseQuoted()
	default:
		return f.parsePlain(false)
	}
}

func (f *flowParser) parseSeq() (*Node, error) {
	start := f.pos
	f.pos++ // consume '['
	n := &Node{Kind: SeqNode, Line: f.line, Column: f.col(start), EndLine: f.line}
	f.skipWS()
	if f.peek() == ']' {
		f.pos++
		return n, nil
	}
	for {
		f.skipWS()
		if f.peek() == ']' { // tolerate trailing comma
			f.pos++
			return n, nil
		}
		item, err := f.parseValue()
		if err != nil {
			return nil, err
		}
		n.Items = append(n.Items, item)
		f.skipWS()
		switch f.peek() {
		case ',':
			f.pos++
			continue
		case ']':
			f.pos++
			return n, nil
		case 0:
			return nil, f.errAt(len(f.s), "unclosed-flow", "unterminated flow sequence")
		default:
			return nil, f.errAt(f.pos, "expected-delimiter", "expected ',' or ']' in flow sequence")
		}
	}
}

func (f *flowParser) parseMap() (*Node, error) {
	start := f.pos
	f.pos++ // consume '{'
	m := &Node{Kind: MapNode, Line: f.line, Column: f.col(start), EndLine: f.line}
	f.skipWS()
	if f.peek() == '}' {
		f.pos++
		return m, nil
	}
	for {
		f.skipWS()
		if f.peek() == '}' { // tolerate trailing comma
			f.pos++
			return m, nil
		}
		key, err := f.parseFlowKey()
		if err != nil {
			return nil, err
		}
		f.skipWS()
		if f.peek() != ':' {
			return nil, f.errAt(f.pos, "expected-colon", "expected ':' after flow mapping key")
		}
		colonPos := f.pos
		f.pos++ // consume ':'
		f.skipWS()

		var val *Node
		if f.peek() == ',' || f.peek() == '}' || f.peek() == 0 {
			val = nullNode(f.line, f.col(colonPos+1))
		} else {
			val, err = f.parseValue()
			if err != nil {
				return nil, err
			}
		}
		m.Entries = append(m.Entries, &Entry{Key: key, Value: val, KeyLine: f.line})
		f.skipWS()
		switch f.peek() {
		case ',':
			f.pos++
			continue
		case '}':
			f.pos++
			return m, nil
		case 0:
			return nil, f.errAt(len(f.s), "unclosed-flow", "unterminated flow mapping")
		default:
			return nil, f.errAt(f.pos, "expected-delimiter", "expected ',' or '}' in flow mapping")
		}
	}
}

// parseFlowKey parses a mapping key in flow context: quoted scalar or a
// plain token terminated by ':'.
func (f *flowParser) parseFlowKey() (*Node, error) {
	f.skipWS()
	if f.peek() == '"' || f.peek() == '\'' {
		return f.parseQuoted()
	}
	start := f.pos
	for f.pos < len(f.s) {
		c := f.s[f.pos]
		if c == ':' || c == ',' || c == '}' || c == ']' || c == ' ' || c == '\t' {
			break
		}
		f.pos++
	}
	text := strings.TrimSpace(f.s[start:f.pos])
	if text == "" {
		return nil, f.errAt(start, "empty-key", "empty flow mapping key")
	}
	return parseScalarNode(text, f.line, f.col(start))
}

func (f *flowParser) parseQuoted() (*Node, error) {
	start := f.pos
	quote := f.s[f.pos]
	end := f.quotedEnd(start, quote)
	if end < 0 {
		return nil, f.errAt(start, "unterminated-quote", "unterminated quoted scalar")
	}
	f.pos = end + 1
	return parseScalarNode(f.s[start:end+1], f.line, f.col(start))
}

// quotedEnd finds the closing quote of a quoted lexeme starting at start,
// honoring double-quote escapes and doubled single quotes.
func (f *flowParser) quotedEnd(start int, quote byte) int {
	i := start + 1
	for i < len(f.s) {
		c := f.s[i]
		if quote == '"' && c == '\\' {
			i += 2
			continue
		}
		if c == quote {
			if quote == '\'' && i+1 < len(f.s) && f.s[i+1] == '\'' {
				i += 2
				continue
			}
			return i
		}
		i++
	}
	return -1
}

// parsePlain parses a plain flow scalar. When stopAtColon is set it also
// stops at ':' (used for plain mapping keys handled by parseFlowKey instead;
// this path is used for values).
func (f *flowParser) parsePlain(stopAtColon bool) (*Node, error) {
	start := f.pos
	depth := 0
	for f.pos < len(f.s) {
		c := f.s[f.pos]
		if c == '[' || c == '{' {
			depth++
		} else if c == ']' || c == '}' {
			if depth == 0 {
				break
			}
			depth--
		} else if depth == 0 {
			if c == ',' || c == ']' || c == '}' {
				break
			}
			if stopAtColon && c == ':' {
				break
			}
		}
		f.pos++
	}
	text := strings.TrimSpace(f.s[start:f.pos])
	if text == "" {
		return nullNode(f.line, f.col(start)), nil
	}
	return parseScalarNode(text, f.line, f.col(start))
}
