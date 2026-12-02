package yamldiff

import (
	"errors"
)

// Kind is the kind of a Change.
type Kind string

const (
	// KindAdd is a node present only in the new document (新增).
	KindAdd Kind = "add"
	// KindDelete is a node present only in the old document (删除).
	KindDelete Kind = "delete"
	// KindChange is a matched node whose value/type differs (变更).
	KindChange Kind = "change"
	// KindMove is a key-matched list entry whose order changed and which is
	// not part of the chosen longest retained subsequence (移动).
	KindMove Kind = "move"
)

// Chinese returns the Chinese label used in human-readable output.
func (k Kind) Chinese() string {
	switch k {
	case KindAdd:
		return "新增"
	case KindDelete:
		return "删除"
	case KindChange:
		return "变更"
	case KindMove:
		return "移动"
	default:
		return string(k)
	}
}

// Change is one semantic difference between two documents.
type Change struct {
	// Path is the canonical path, e.g. spec.containers[name=web].image.
	Path string
	// Kind is the change kind.
	Kind Kind
	// Old is the old node at the change point (nil for additions).
	Old *Node
	// New is the new node at the change point (nil for deletions).
	New *Node
	// OldIndex/NewIndex are the list positions for move changes.
	OldIndex int
	NewIndex int
	// Sensitive is true when the change path crosses a sensitive key;
	// textual output must render values as <redacted>.
	Sensitive bool
}

// Diff computes the semantic changes from oldDoc to newDoc using the shared
// matching rules. It returns the Change list; non-fatal matching warnings
// are discarded. Use DiffDetailed to also receive warnings.
func Diff(oldDoc, newDoc *Document, opts ...Option) ([]Change, error) {
	changes, _, err := DiffDetailed(oldDoc, newDoc, opts...)
	return changes, err
}

// DiffDetailed is Diff plus the warning list (e.g. keyed->index fallback).
func DiffDetailed(oldDoc, newDoc *Document, opts ...Option) ([]Change, []Warning, error) {
	if oldDoc == nil || oldDoc.Root == nil {
		return nil, nil, errors.New("yamldiff: old document is nil")
	}
	if newDoc == nil || newDoc.Root == nil {
		return nil, nil, errors.New("yamldiff: new document is nil")
	}
	cfg := newConfig(opts)
	var changes []Change
	var warns []Warning
	d := &differ{cfg: cfg, warns: &warns}
	d.diffNode(oldDoc.Root, newDoc.Root, Path{}, &changes)
	return changes, warns, nil
}

// DiffText parses two YAML texts and returns their changes and warnings.
// A parse error is returned as *ParseError with line/column.
func DiffText(oldText, newText string, opts ...Option) ([]Change, []Warning, error) {
	oldDoc, err := Parse([]byte(oldText))
	if err != nil {
		return nil, nil, err
	}
	newDoc, err := Parse([]byte(newText))
	if err != nil {
		return nil, nil, err
	}
	return DiffDetailed(oldDoc, newDoc, opts...)
}

type differ struct {
	cfg   config
	warns *[]Warning
}

func (d *differ) diffNode(oldN, newN *Node, p Path, out *[]Change) {
	if oldN == nil {
		oldN = nullNode(0, 0)
	}
	if newN == nil {
		newN = nullNode(0, 0)
	}

	if oldN.Kind == MapNode && newN.Kind == MapNode {
		d.diffMap(oldN, newN, p, out)
		return
	}
	if oldN.Kind == SeqNode && newN.Kind == SeqNode {
		d.diffSeq(oldN, newN, p, out)
		return
	}
	if oldN.Kind == ScalarNode && newN.Kind == ScalarNode && ValuesEqual(oldN.V, newN.V) {
		return
	}

	*out = append(*out, Change{
		Path:      pathOrRoot(p),
		Kind:      KindChange,
		Old:       oldN,
		New:       newN,
		Sensitive: p.HasSensitiveKey(),
	})
}

func (d *differ) diffMap(oldM, newM *Node, p Path, out *[]Change) {
	al := alignMap(oldM, newM)

	// Matched entries first, in old order, so nested changes read in
	// document order.
	for _, pr := range al.Pairs {
		kp := p.Map(keyPathText(pr.OldEntry.Key))
		d.diffNode(pr.OldEntry.Value, pr.NewEntry.Value, kp, out)
	}
	for _, oe := range al.OldOnly {
		kp := p.Map(keyPathText(oe.Key))
		*out = append(*out, Change{
			Path:      kp.String(),
			Kind:      KindDelete,
			Old:       oe.Value,
			Sensitive: kp.HasSensitiveKey(),
		})
	}
	for _, ne := range al.NewOnly {
		kp := p.Map(keyPathText(ne.Key))
		*out = append(*out, Change{
			Path:      kp.String(),
			Kind:      KindAdd,
			New:       ne.Value,
			Sensitive: kp.HasSensitiveKey(),
		})
	}
}

func (d *differ) diffSeq(oldS, newS *Node, p Path, out *[]Change) {
	al := alignSeq(oldS, newS, p, d.cfg, d.warns)

	if al.Keyed {
		field := al.Field
		maskField := IsSensitiveKey(field)

		matchPath := func(k *Value) Path {
			return p.Match(field, matchValueText(k), maskField)
		}

		// Internal changes for matched entries, in old order. Movements are
		// reported separately so a moved-and-modified entry yields one of
		// each; internal paths stay key-based and ignore indices.
		for _, pr := range al.Pairs {
			mp := matchPath(pr.Key)
			d.diffNode(pr.Old, pr.New, mp, out)
		}
		for _, pr := range al.Pairs {
			if !al.MovedOld[pr.OldIndex] {
				continue
			}
			mp := matchPath(pr.Key)
			*out = append(*out, Change{
				Path:      mp.String(),
				Kind:      KindMove,
				Old:       pr.Old,
				New:       pr.New,
				OldIndex:  pr.OldIndex,
				NewIndex:  pr.NewIndex,
				Sensitive: mp.HasSensitiveKey() || maskField,
			})
		}
		for _, oo := range al.OldOnly {
			mp := matchPath(oo.Key)
			*out = append(*out, Change{
				Path:      mp.String(),
				Kind:      KindDelete,
				Old:       oo.Node,
				OldIndex:  oo.Index,
				Sensitive: mp.HasSensitiveKey() || maskField,
			})
		}
		for _, no := range al.NewOnly {
			mp := matchPath(no.Key)
			*out = append(*out, Change{
				Path:      mp.String(),
				Kind:      KindAdd,
				New:       no.Node,
				NewIndex:  no.Index,
				Sensitive: mp.HasSensitiveKey() || maskField,
			})
		}
		return
	}

	// Positional fallback: compare same indices, then tail add/delete.
	n := len(oldS.Items)
	if len(newS.Items) < n {
		n = len(newS.Items)
	}
	for i := 0; i < n; i++ {
		d.diffNode(oldS.Items[i], newS.Items[i], p.Index(i), out)
	}
	for i := n; i < len(oldS.Items); i++ {
		ip := p.Index(i)
		*out = append(*out, Change{
			Path:      ip.String(),
			Kind:      KindDelete,
			Old:       oldS.Items[i],
			OldIndex:  i,
			Sensitive: ip.HasSensitiveKey(),
		})
	}
	for i := n; i < len(newS.Items); i++ {
		ip := p.Index(i)
		*out = append(*out, Change{
			Path:      ip.String(),
			Kind:      KindAdd,
			New:       newS.Items[i],
			NewIndex:  i,
			Sensitive: ip.HasSensitiveKey(),
		})
	}
}

func pathOrRoot(p Path) string {
	s := p.String()
	if s == "" {
		return "$"
	}
	return s
}
