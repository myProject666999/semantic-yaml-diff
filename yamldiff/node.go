package yamldiff

import (
	"fmt"
	"os"
)

// NodeKind identifies the kind of a parsed YAML node.
type NodeKind int

const (
	// ScalarNode is a scalar (see Value for the resolved type).
	ScalarNode NodeKind = iota
	// MapNode is an ordered block or flow mapping.
	MapNode
	// SeqNode is an ordered block or flow sequence.
	SeqNode
)

// Comment is one physical comment line or the trailing comment on a line.
// Text is the raw comment from '#' to the end of the line (trimmed of
// trailing whitespace), including the leading '#'.
type Comment struct {
	// Text is the comment text including '#', e.g. "# note".
	Text string
	// Line is the 1-based physical line number of the comment.
	Line int
	// Column is the 1-based byte column of the '#'.
	Column int
}

// Entry is one ordered mapping pair.
type Entry struct {
	// Key is the scalar key node (its resolved Value gives key identity).
	Key *Node
	// Value is the value node (scalar, map or sequence).
	Value *Node
	// KeyLine is the 1-based physical line where the key starts.
	KeyLine int
	// Lead are the contiguous comment-only lines immediately above KeyLine
	// with no blank line between the last comment and the key line.
	Lead []*Comment
	// Trail is the comment written at the end of the key line, if any.
	Trail *Comment
}

// GapGroup is a run of comment-only lines that is not tightly attached to a
// node. Such comments belong to the containing container and are anchored to
// the preceding direct sibling (AnchorIndex, -1 = container start).
type GapGroup struct {
	// Comments are the consecutive comment lines of the group, in order.
	Comments []*Comment
	// AnchorIndex is the index of the preceding direct child in the
	// container's child order (Entries for maps, Items for sequences),
	// or -1 when the group is at the container start.
	AnchorIndex int
	// StartLine/EndLine are the 1-based physical line span of the group.
	StartLine int
	EndLine   int
}

// Node is a parsed YAML node.
type Node struct {
	// Kind is the node kind.
	Kind NodeKind
	// Line/Column are the 1-based position of the node's first token.
	Line   int
	Column int
	// EndLine is the 1-based last physical line occupied by the node's
	// source extent (used for comment placement).
	EndLine int
	// DashLine is the line of the '-' indicator for a sequence item node;
	// zero otherwise. A sequence item that is a mapping carries the dash
	// line here even though its first key may sit on the same line.
	DashLine int

	// V is the resolved scalar value for ScalarNode.
	V *Value

	// Entries are the ordered mapping entries for MapNode.
	Entries []*Entry
	// Items are the ordered sequence items for SeqNode.
	Items []*Node

	// Lead are the tight above-line comments for a sequence item (the node
	// is the item) or for the root when applicable. Mapping-entry comments
	// live on Entry.
	Lead []*Comment
	// Trail is the same-line trailing comment of a sequence item's dash
	// line. Mapping key-line trailing comments live on Entry.
	Trail *Comment

	// Gaps are the container-level floating comment groups for MapNode and
	// SeqNode.
	Gaps []*GapGroup

	// ID is a process-unique id within the owning Document, used to build
	// old->new identity correspondences during Apply.
	ID int
}

// Document is a parsed YAML subset document together with its original
// source bytes and per-line lexical information.
type Document struct {
	// Root is the root node (a null scalar for empty input).
	Root *Node
	// Source is the exact original input bytes.
	Source []byte
	// Lines holds one LineInfo per physical line (without the line ending).
	Lines []*LineInfo
}

// LineInfo is the lexical classification of one physical source line.
type LineInfo struct {
	// No is the 1-based line number.
	No int
	// Raw is the line content without '\n' and without a trailing '\r'.
	Raw string
	// Indent is the number of leading space bytes.
	Indent int
	// Code is Raw with leading indentation removed, the trailing comment
	// removed and trailing whitespace trimmed.
	Code string
	// Comment is the trailing comment on the line, if any.
	Comment *Comment
	// Blank is true for empty or whitespace-only lines.
	Blank bool
	// CommentOnly is true when the line contains only a comment (and
	// leading whitespace).
	CommentOnly bool
}

// ParseError describes a rejected input with a precise position. Its Error
// text never includes source text or values.
type ParseError struct {
	// Line is the 1-based line number.
	Line int
	// Column is the 1-based byte column.
	Column int
	// Reason is a short machine-readable reason code.
	Reason string
	// Message is a human-readable explanation without source text.
	Message string
}

func (e *ParseError) Error() string {
	return fmt.Sprintf("yaml parse error (%s) at line %d, column %d: %s",
		e.Reason, e.Line, e.Column, e.Message)
}

// parseErrorf builds a ParseError at the given line/column.
func parseErrorf(line, col int, reason, format string, args ...any) *ParseError {
	return &ParseError{
		Line:    line,
		Column:  col,
		Reason:  reason,
		Message: fmt.Sprintf(format, args...),
	}
}

// ReadFile parses a YAML subset file from disk.
func ReadFile(path string) (*Document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}
