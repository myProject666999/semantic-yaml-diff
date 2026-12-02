package yamldiff

import (
	"strings"
)

// Parse parses data as a YAML subset document. The returned Document retains
// the exact source bytes and per-line information needed by Apply.
//
// Every rejection is a *ParseError with 1-based Line and Column; error
// messages never contain source text.
func Parse(data []byte) (*Document, error) {
	src := data
	// Strip a UTF-8 BOM so the first line classifies normally.
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		src = src[3:]
	}

	rawLines := strings.Split(string(src), "\n")
	// The split produces a trailing "" after a final newline; drop it.
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}

	lines := make([]*LineInfo, 0, len(rawLines))
	for i, rl := range rawLines {
		no := i + 1
		raw := strings.TrimSuffix(rl, "\r")

		indent := 0
		for indent < len(raw) && raw[indent] == ' ' {
			indent++
		}
		if indent < len(raw) && raw[indent] == '\t' {
			return nil, parseErrorf(no, indent+1, "tab-indent",
				"tabs are not allowed for indentation in this YAML subset")
		}

		li := &LineInfo{No: no, Raw: raw, Indent: indent}
		if strings.TrimSpace(raw) == "" {
			li.Blank = true
			lines = append(lines, li)
			continue
		}

		codeStart := indent
		if hash := scanCommentHash(raw); hash >= 0 {
			li.Comment = &Comment{
				Text:   strings.TrimRight(raw[hash:], " \t"),
				Line:   no,
				Column: hash + 1,
			}
			li.Code = strings.TrimRight(raw[codeStart:hash], " \t")
		} else {
			li.Code = strings.TrimRight(raw[codeStart:], " \t")
		}
		if strings.TrimSpace(li.Code) == "" && li.Comment != nil {
			li.CommentOnly = true
		}
		lines = append(lines, li)
	}

	p := &parser{lines: lines}
	doc := &Document{Source: data, Lines: lines}

	root, err := p.parseRoot()
	if err != nil {
		return nil, err
	}
	assignIDs(root, new(int))
	doc.Root = root

	if err := attachComments(doc); err != nil {
		return nil, err
	}
	return doc, nil
}

type parser struct {
	lines []*LineInfo
	pos   int // index into lines; line No == index+1
}

func (p *parser) cur() *LineInfo {
	if p.pos < len(p.lines) {
		return p.lines[p.pos]
	}
	return nil
}

// scanCommentHash returns the byte index of the '#' that starts a comment,
// or -1. A '#' starts a comment only at the beginning of the line or after
// whitespace; '#' inside quotes is literal.
func scanCommentHash(s string) int {
	inSingle, inDouble := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDouble {
			if c == '\\' {
				i++ // skip escaped byte
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++ // doubled quote
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '#':
			if i == 0 || s[i-1] == ' ' || s[i-1] == '\t' {
				return i
			}
		}
	}
	return -1
}

func isDashLine(ln *LineInfo) bool {
	c := ln.Code
	return c == "-" || (strings.HasPrefix(c, "-") && len(c) > 1 && (c[1] == ' ' || c[1] == '\t'))
}

func isDocMarker(code string) bool {
	return code == "---" || strings.HasPrefix(code, "--- ") ||
		code == "..." || strings.HasPrefix(code, "... ")
}

// findMapColon returns the index in s of the mapping colon introducing a
// pair, or -1. The colon must be at end of s or followed by whitespace and
// must not sit inside quotes or nested flow brackets.
func findMapColon(s string) int {
	inSingle, inDouble := false, false
	depth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inDouble {
			if c == '\\' {
				i++
				continue
			}
			if c == '"' {
				inDouble = false
			}
			continue
		}
		if inSingle {
			if c == '\'' {
				if i+1 < len(s) && s[i+1] == '\'' {
					i++
					continue
				}
				inSingle = false
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
		case '\'':
			inSingle = true
		case '[', '{':
			depth++
		case ']', '}':
			if depth > 0 {
				depth--
			}
		case ':':
			if depth == 0 && (i+1 == len(s) || s[i+1] == ' ' || s[i+1] == '\t') {
				return i
			}
		}
	}
	return -1
}

func (p *parser) parseRoot() (*Node, error) {
	idx := p.firstStructural(0)
	if idx < 0 {
		return &Node{
			Kind:    ScalarNode,
			Line:    1,
			Column:  1,
			EndLine: 1,
			V:       &Value{Type: TypeNull, Raw: ""},
		}, nil
	}
	p.pos = idx
	ln := p.cur()
	if isDocMarker(ln.Code) {
		return nil, parseErrorf(ln.No, ln.Indent+1, "multi-document",
			"document markers and multi-document streams are not supported")
	}
	if isDashLine(ln) {
		return p.parseSeq(ln.Indent)
	}
	if findMapColon(ln.Code) >= 0 {
		return p.parseMap(ln.Indent)
	}
	// Root-level flow collection or plain scalar.
	p.pos++
	return parseInlineValue(ln.Code, ln.No, ln.Indent+1)
}

// firstStructural returns the index of the first line at or after from that
// is neither blank nor comment-only.
func (p *parser) firstStructural(from int) int {
	for i := from; i < len(p.lines); i++ {
		if !p.lines[i].Blank && !p.lines[i].CommentOnly {
			return i
		}
	}
	return -1
}

// nextStructuralIndex scans from p.pos for the next structural line without
// consuming it.
func (p *parser) nextStructuralIndex() int {
	for j := p.pos; j < len(p.lines); j++ {
		if !p.lines[j].Blank && !p.lines[j].CommentOnly {
			return j
		}
	}
	return -1
}

func (p *parser) parseMap(indent int) (*Node, error) {
	m := &Node{Kind: MapNode, Column: indent + 1}
	if ln := p.cur(); ln != nil {
		m.Line = ln.No
	}
	if err := p.mapLoop(m, indent); err != nil {
		return nil, err
	}
	if len(m.Entries) > 0 {
		m.EndLine = m.Entries[len(m.Entries)-1].Value.EndLine
		if m.EndLine < m.Entries[len(m.Entries)-1].KeyLine {
			m.EndLine = m.Entries[len(m.Entries)-1].KeyLine
		}
	} else if ln := p.cur(); ln != nil {
		m.EndLine = ln.No
	}
	return m, nil
}

func (p *parser) mapLoop(m *Node, indent int) error {
	for p.pos < len(p.lines) {
		ln := p.lines[p.pos]
		if ln.Blank || ln.CommentOnly {
			p.pos++
			continue
		}
		if isDocMarker(ln.Code) {
			return parseErrorf(ln.No, ln.Indent+1, "multi-document",
				"document markers and multi-document streams are not supported")
		}
		if ln.Indent < indent {
			break
		}
		if ln.Indent > indent {
			return parseErrorf(ln.No, ln.Indent+1, "bad-indent",
				"unexpected indentation while parsing mapping")
		}
		if isDashLine(ln) {
			return parseErrorf(ln.No, ln.Indent+1, "mixed-block",
				"sequence item is not allowed at mapping indentation without a key")
		}
		ci := findMapColon(ln.Code)
		if ci < 0 {
			return parseErrorf(ln.No, ln.Indent+1, "expected-map-key",
				"expected a mapping key followed by ':'")
		}
		e, err := p.parsePhysicalEntry(ln)
		if err != nil {
			return err
		}
		m.Entries = append(m.Entries, e)
	}
	return nil
}

// parsePhysicalEntry consumes the current physical key line and parses the
// entry it starts.
func (p *parser) parsePhysicalEntry(ln *LineInfo) (*Entry, error) {
	p.pos++ // consume the key line
	return p.parseEntryCode(ln.No, ln.Code, ln.Indent+1, ln.Indent)
}

// parseEntryCode parses `key: value` from a code string whose first byte is
// at source column baseCol. keyIndent0 is the 0-based column where the key
// starts in the source (used to decide nested-block indentation).
func (p *parser) parseEntryCode(lineNo int, code string, baseCol, keyIndent0 int) (*Entry, error) {
	ci := findMapColon(code)
	if ci < 0 {
		return nil, parseErrorf(lineNo, baseCol, "expected-map-key",
			"expected a mapping key followed by ':'")
	}
	keyPart := code[:ci]
	keyLead := 0
	for keyLead < len(keyPart) && (keyPart[keyLead] == ' ' || keyPart[keyLead] == '\t') {
		keyLead++
	}
	keyText := strings.TrimSpace(keyPart)
	keyCol := baseCol + keyLead

	keyNode, err := parseScalarNode(keyText, lineNo, keyCol)
	if err != nil {
		return nil, err
	}

	rest := code[ci+1:]
	valLead := 0
	for valLead < len(rest) && (rest[valLead] == ' ' || rest[valLead] == '\t') {
		valLead++
	}
	valText := strings.TrimSpace(rest)
	valCol := baseCol + ci + 1 + valLead

	e := &Entry{Key: keyNode, KeyLine: lineNo}
	if valText != "" {
		e.Value, err = parseInlineValue(valText, lineNo, valCol)
		if err != nil {
			return nil, err
		}
	} else {
		e.Value, err = p.parseBlockValue(keyIndent0, lineNo)
		if err != nil {
			return nil, err
		}
	}
	return e, nil
}

// parseBlockValue parses a value whose key line had no inline content. The
// following structural line decides the value kind. A block sequence may be
// indented at the same column as its key; a nested mapping must be deeper.
func (p *parser) parseBlockValue(keyIndent0, keyLine int) (*Node, error) {
	j := p.nextStructuralIndex()
	if j < 0 {
		return nullNode(keyLine, keyIndent0+1), nil
	}
	nxt := p.lines[j]
	if isDocMarker(nxt.Code) {
		return nil, parseErrorf(nxt.No, nxt.Indent+1, "multi-document",
			"document markers and multi-document streams are not supported")
	}
	if isDashLine(nxt) {
		if nxt.Indent >= keyIndent0 {
			return p.parseSeq(nxt.Indent)
		}
		return nullNode(keyLine, keyIndent0+1), nil
	}
	if findMapColon(nxt.Code) >= 0 {
		if nxt.Indent > keyIndent0 {
			return p.parseMap(nxt.Indent)
		}
		return nullNode(keyLine, keyIndent0+1), nil
	}
	// A single following indented line holding a flow collection or plain
	// scalar is accepted as the value.
	if nxt.Indent > keyIndent0 {
		p.pos = j + 1
		return parseInlineValue(nxt.Code, nxt.No, nxt.Indent+1)
	}
	return nullNode(keyLine, keyIndent0+1), nil
}

func (p *parser) parseSeq(indent int) (*Node, error) {
	s := &Node{Kind: SeqNode, Column: indent + 1}
	if ln := p.cur(); ln != nil {
		s.Line = ln.No
	}
	for p.pos < len(p.lines) {
		ln := p.lines[p.pos]
		if ln.Blank || ln.CommentOnly {
			p.pos++
			continue
		}
		if isDocMarker(ln.Code) {
			return nil, parseErrorf(ln.No, ln.Indent+1, "multi-document",
				"document markers and multi-document streams are not supported")
		}
		if ln.Indent != indent || !isDashLine(ln) {
			break
		}
		item, err := p.parseSeqItem(ln)
		if err != nil {
			return nil, err
		}
		s.Items = append(s.Items, item)
		if item.EndLine > s.EndLine {
			s.EndLine = item.EndLine
		}
	}
	if s.EndLine == 0 && len(s.Items) > 0 {
		s.EndLine = s.Items[len(s.Items)-1].EndLine
	}
	return s, nil
}

func (p *parser) parseSeqItem(ln *LineInfo) (*Node, error) {
	// ln.Code has leading indentation and any trailing comment removed, so
	// slicing it keeps comment text out of scalar values.
	code := ln.Code
	dashCol := ln.Indent + 1 // 1-based column of '-' (code[0] == '-')
	after := code[1:]
	j := 0
	for j < len(after) && (after[j] == ' ' || after[j] == '\t') {
		j++
	}
	content := after[j:]
	contentCol := dashCol + 1 + j // 1-based column of content[0]

	if strings.TrimSpace(content) == "" {
		// Bare '-' : the item value is a nested block (or null).
		p.pos++
		child, err := p.parseBlockValue(ln.Indent, ln.No)
		if err != nil {
			return nil, err
		}
		child.DashLine = ln.No
		if child.Line == 0 {
			child.Line = ln.No
		}
		return child, nil
	}

	if strings.HasPrefix(content, "[") || strings.HasPrefix(content, "{") {
		p.pos++
		node, err := parseInlineValue(strings.TrimSpace(content), ln.No, contentCol)
		if err != nil {
			return nil, err
		}
		node.DashLine = ln.No
		return node, nil
	}

	if findMapColon(content) >= 0 {
		// Inline mapping start: "- key: value" with further aligned keys.
		mp := &Node{Kind: MapNode, Line: ln.No, Column: contentCol, DashLine: ln.No}
		p.pos++ // consume the dash line before parsing the (possibly block) value
		e, err := p.parseEntryCode(ln.No, content, contentCol, contentCol-1)
		if err != nil {
			return nil, err
		}
		mp.Entries = append(mp.Entries, e)
		if err := p.mapLoop(mp, contentCol-1); err != nil {
			return nil, err
		}
		mp.EndLine = mp.Entries[len(mp.Entries)-1].Value.EndLine
		if mp.EndLine < ln.No {
			mp.EndLine = ln.No
		}
		return mp, nil
	}

	// Plain scalar item.
	p.pos++
	node, err := parseScalarNode(strings.TrimSpace(content), ln.No, contentCol)
	if err != nil {
		return nil, err
	}
	node.DashLine = ln.No
	return node, nil
}

func nullNode(line, col int) *Node {
	return &Node{
		Kind:    ScalarNode,
		Line:    line,
		Column:  col,
		EndLine: line,
		V:       &Value{Type: TypeNull, Raw: ""},
	}
}

// parseInlineValue parses a scalar or single-line flow collection starting
// at source column col on line.
func parseInlineValue(text string, line, col int) (*Node, error) {
	t := strings.TrimSpace(text)
	if t == "" {
		return nullNode(line, col), nil
	}
	if t[0] == '[' || t[0] == '{' {
		return parseFlow(t, line, col)
	}
	return parseScalarNode(t, line, col)
}

// parseScalarNode resolves a scalar lexeme. Quoted scalars are unescaped and
// always become strings; unsupported indicators produce position errors.
func parseScalarNode(text string, line, col int) (*Node, error) {
	if len(text) == 0 {
		return nullNode(line, col), nil
	}
	first := text[0]
	if first == '"' || first == '\'' {
		if len(text) < 2 || text[len(text)-1] != first {
			return nil, parseErrorf(line, col, "unterminated-quote",
				"unterminated quoted scalar")
		}
		var body string
		if first == '"' {
			b, err := unquoteDouble(text[1 : len(text)-1])
			if err != nil {
				return nil, parseErrorf(line, col, "bad-escape",
					"invalid escape sequence in double-quoted scalar")
			}
			body = b
		} else {
			body = unquoteSingle(text[1 : len(text)-1])
		}
		return &Node{
			Kind:    ScalarNode,
			Line:    line,
			Column:  col,
			EndLine: line,
			V:       &Value{Type: TypeString, Str: body, Raw: text, Quoted: true},
		}, nil
	}

	if err := checkUnsupportedPlain(text, line, col); err != nil {
		return nil, err
	}
	return &Node{
		Kind:    ScalarNode,
		Line:    line,
		Column:  col,
		EndLine: line,
		V:       resolvePlain(text),
	}, nil
}

// checkUnsupportedPlain rejects anchors, aliases, tags and block scalar
// indicators with a positioned error that does not echo the token.
func checkUnsupportedPlain(text string, line, col int) error {
	switch {
	case strings.HasPrefix(text, "&"):
		return parseErrorf(line, col, "anchor-unsupported",
			"anchors are not supported in this YAML subset")
	case strings.HasPrefix(text, "*"):
		return parseErrorf(line, col, "alias-unsupported",
			"aliases are not supported in this YAML subset")
	case strings.HasPrefix(text, "!"):
		return parseErrorf(line, col, "tag-unsupported",
			"tags are not supported in this YAML subset")
	case isBlockScalarIndicator(text):
		return parseErrorf(line, col, "block-scalar-unsupported",
			"block scalars ('|' and '>') are not supported in this YAML subset")
	}
	return nil
}

func isBlockScalarIndicator(t string) bool {
	if t != "|" && t != ">" {
		// |- , |+ , |2 , |2- , >- , >2+ ...
		if len(t) >= 2 && (t[0] == '|' || t[0] == '>') {
			rest := t[1:]
			if len(rest) <= 2 {
				ok := true
				hasDigit, hasChomp := false, false
				for _, c := range rest {
					switch {
					case c >= '0' && c <= '9':
						hasDigit = true
					case c == '-' || c == '+':
						hasChomp = true
					default:
						ok = false
					}
				}
				if ok && !(hasDigit && hasChomp && len(rest) != 2) && (hasDigit || hasChomp) {
					return true
				}
			}
		}
		return false
	}
	return true
}

func assignIDs(n *Node, next *int) {
	if n == nil {
		return
	}
	n.ID = *next
	*next++
	for _, e := range n.Entries {
		assignIDs(e.Key, next)
		assignIDs(e.Value, next)
	}
	for _, it := range n.Items {
		assignIDs(it, next)
	}
}
