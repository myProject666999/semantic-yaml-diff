package yamldiff

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// FormatChange renders one Change as a single human-readable line containing
// the Chinese kind label, the stable English kind token and the canonical
// path. Sensitive values are always rendered as <redacted> on both sides.
func FormatChange(c Change) string {
	path := c.Path
	if path == "" {
		path = "$"
	}
	detail := ""
	switch c.Kind {
	case KindAdd:
		if c.New != nil && c.New.Kind == ScalarNode {
			detail = ": " + BriefNode(c.New, c.Sensitive)
		}
	case KindDelete:
		if c.Old != nil && c.Old.Kind == ScalarNode {
			detail = ": " + BriefNode(c.Old, c.Sensitive)
		}
	case KindChange:
		detail = ": " + BriefNode(c.Old, c.Sensitive) + " -> " + BriefNode(c.New, c.Sensitive)
	case KindMove:
		detail = fmt.Sprintf(": index %d -> %d", c.OldIndex, c.NewIndex)
	}
	return fmt.Sprintf("%s [%s] %s%s", c.Kind.Chinese(), c.Kind, path, detail)
}

// FormatWarning renders one warning as a single stderr line.
func FormatWarning(w Warning) string {
	return w.Error()
}

// BriefNode renders a node value for textual output. For scalar nodes it is
// the source lexeme (or <redacted> when sensitive); for containers it is a
// compact type/size summary so container changes never dump nested values
// (and therefore cannot leak sensitive descendants).
func BriefNode(n *Node, sensitive bool) string {
	if n == nil {
		return ""
	}
	if sensitive {
		return redacted
	}
	switch n.Kind {
	case ScalarNode:
		if n.V == nil {
			return "null"
		}
		return n.V.Display()
	case MapNode:
		return fmt.Sprintf("<map:%d>", len(n.Entries))
	case SeqNode:
		return fmt.Sprintf("<seq:%d>", len(n.Items))
	default:
		return "<node>"
	}
}

// ChangeJSON is the machine-readable JSON representation of a Change with
// values already redacted.
type ChangeJSON struct {
	Path        string `json:"path"`
	Kind        string `json:"kind"`
	KindChinese string `json:"kindChinese"`
	Old         string `json:"old,omitempty"`
	New         string `json:"new,omitempty"`
	OldIndex    int    `json:"oldIndex,omitempty"`
	NewIndex    int    `json:"newIndex,omitempty"`
	Sensitive   bool   `json:"sensitive,omitempty"`
}

// ToJSON converts a Change to its safe JSON DTO.
func (c Change) ToJSON() ChangeJSON {
	j := ChangeJSON{
		Path:        c.Path,
		Kind:        string(c.Kind),
		KindChinese: c.Kind.Chinese(),
		Sensitive:   c.Sensitive,
		OldIndex:    c.OldIndex,
		NewIndex:    c.NewIndex,
	}
	switch c.Kind {
	case KindAdd:
		j.New = BriefNode(c.New, c.Sensitive)
	case KindDelete:
		j.Old = BriefNode(c.Old, c.Sensitive)
	case KindChange:
		j.Old = BriefNode(c.Old, c.Sensitive)
		j.New = BriefNode(c.New, c.Sensitive)
	case KindMove:
		// Positions already carry the movement; identity is in the path.
	}
	return j
}

// MarshalChangesJSON encodes a change list as a pretty JSON array with
// HTML escaping disabled so redaction markers stay readable/greppable.
func MarshalChangesJSON(changes []Change) ([]byte, error) {
	dto := make([]ChangeJSON, 0, len(changes))
	for _, c := range changes {
		dto = append(dto, c.ToJSON())
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(dto); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}
