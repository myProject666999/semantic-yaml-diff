package yamldiff

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Apply merges old comments into the new document. The new document is the
// base: its structure, key order, list order and scalar spellings are used
// verbatim as the output skeleton. Comments from the old document are carried
// over by node identity, using the very same alignMap/alignSeq matching as
// Diff. Comments that already exist on the new side win; comments of deleted
// nodes are dropped; floating gap comments are re-anchored after their
// preceding surviving sibling.
//
// When both documents carry identical source bytes the exact source is
// returned, so Apply(d, d) is byte-identical to d's source.
func Apply(oldDoc, newDoc *Document, opts ...Option) (string, error) {
	if oldDoc == nil || oldDoc.Root == nil {
		return "", errors.New("yamldiff: old document is nil")
	}
	if newDoc == nil || newDoc.Root == nil {
		return "", errors.New("yamldiff: new document is nil")
	}
	cfg := newConfig(opts)

	// Identical inputs must round-trip byte-for-byte.
	if string(oldDoc.Source) == string(newDoc.Source) {
		return string(newDoc.Source), nil
	}

	plan := &mergePlan{doc: newDoc, cfg: cfg}
	var warns []Warning
	plan.planNode(oldDoc.Root, newDoc.Root, Path{}, &warns)
	return plan.render(), nil
}

// ApplyText parses two YAML texts and returns the merged output text.
func ApplyText(oldText, newText string, opts ...Option) (string, error) {
	oldDoc, err := Parse([]byte(oldText))
	if err != nil {
		return "", err
	}
	newDoc, err := Parse([]byte(newText))
	if err != nil {
		return "", err
	}
	return Apply(oldDoc, newDoc, opts...)
}

// ApplyFile reads oldPath and newPath, computes the merge and atomically
// writes it to outPath. Both inputs are parsed and the merge is computed
// before any output file is created or replaced, so a parse failure leaves
// a pre-existing outPath untouched and creates no output file.
func ApplyFile(oldPath, newPath, outPath string, opts ...Option) error {
	oldData, err := os.ReadFile(oldPath)
	if err != nil {
		return err
	}
	newData, err := os.ReadFile(newPath)
	if err != nil {
		return err
	}
	oldDoc, err := Parse(oldData)
	if err != nil {
		return err
	}
	newDoc, err := Parse(newData)
	if err != nil {
		return err
	}
	merged, err := Apply(oldDoc, newDoc, opts...)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, statErr := os.Stat(outPath); statErr == nil {
		mode = fi.Mode().Perm()
	}
	return writeFileAtomic(outPath, []byte(merged), mode)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".yamldiff-merge-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

const (
	stackGap  = 0 // floating container comments stack farther from the anchor
	stackLead = 1 // tight lead comments stack closest to the anchor line
)

type insertion struct {
	beforeIdx int        // insert before new-doc line index (0-based); len(lines) = EOF
	indent    int        // indentation to use for the comment lines
	comments  []*Comment // comment lines to insert
	stack     int        // ordering tie-break at the same target index
}

type mergePlan struct {
	doc        *Document
	cfg        config
	insertions []insertion
	trails     map[int]string // new line index -> trailing comment text ('#...')
}

func (m *mergePlan) planNode(oldN, newN *Node, p Path, warns *[]Warning) {
	if oldN == nil || newN == nil {
		return
	}
	if oldN.Kind == MapNode && newN.Kind == MapNode {
		al := alignMap(oldN, newN)
		entryMap := make(map[*Entry]*Entry, len(al.Pairs))
		for _, pr := range al.Pairs {
			entryMap[pr.OldEntry] = pr.NewEntry
			m.planEntryComments(pr.OldEntry, pr.NewEntry)
			kp := p.Map(keyPathText(pr.OldEntry.Key))
			m.planNode(pr.OldEntry.Value, pr.NewEntry.Value, kp, warns)
		}
		m.planMapGaps(oldN, newN, entryMap)
		return
	}
	if oldN.Kind == SeqNode && newN.Kind == SeqNode {
		al := alignSeq(oldN, newN, p, m.cfg, warns)
		itemMap := make(map[*Node]*Node, len(al.Pairs))
		for _, pr := range al.Pairs {
			itemMap[pr.Old] = pr.New
			m.planItemComments(pr.Old, pr.New)
			var cp Path
			if al.Keyed {
				cp = p.Match(al.Field, matchValueText(pr.Key), IsSensitiveKey(al.Field))
			} else {
				cp = p.Index(pr.OldIndex)
			}
			m.planNode(pr.Old, pr.New, cp, warns)
		}
		m.planSeqGaps(oldN, newN, itemMap)
		return
	}
	if oldN.Kind == ScalarNode && newN.Kind == ScalarNode {
		// Root scalar documents carry their lead/trail comments on the root
		// node; scalar value nodes never have attachments (their comments live
		// on the owning Entry/Item), so this is a no-op for nested values.
		m.planScalarComments(oldN, newN)
		return
	}
	// No structural correspondence (kind/type mismatch): old comments cannot
	// be carried by identity; the new skeleton stands on its own.
}

func (m *mergePlan) planScalarComments(oldN, newN *Node) {
	anchorLine := newN.Line
	if anchorLine == 0 {
		return
	}
	lineIdx := anchorLine - 1
	indent := m.lineIndent(anchorLine)
	if len(newN.Lead) == 0 && len(oldN.Lead) > 0 {
		m.addInsertion(lineIdx, indent, oldN.Lead, stackLead)
	}
	if newN.Trail == nil && oldN.Trail != nil {
		if m.trails == nil {
			m.trails = map[int]string{}
		}
		m.trails[lineIdx] = oldN.Trail.Text
	}
}

func (m *mergePlan) planEntryComments(oldE, newE *Entry) {
	if oldE == nil || newE == nil {
		return
	}
	lineIdx := newE.KeyLine - 1
	indent := m.lineIndent(newE.KeyLine)

	// Above-line comments: the new side wins when it already has tight leads.
	if len(newE.Lead) == 0 && len(oldE.Lead) > 0 {
		m.addInsertion(lineIdx, indent, oldE.Lead, stackLead)
	}
	// Same-line trailing comments: the new side wins when present.
	if newE.Trail == nil && oldE.Trail != nil {
		if m.trails == nil {
			m.trails = map[int]string{}
		}
		m.trails[lineIdx] = oldE.Trail.Text
	}
}

func (m *mergePlan) planItemComments(oldI, newI *Node) {
	if oldI == nil || newI == nil {
		return
	}
	anchorLine := newI.DashLine
	if anchorLine == 0 {
		anchorLine = newI.Line
	}
	if anchorLine == 0 {
		return
	}
	lineIdx := anchorLine - 1
	indent := m.lineIndent(anchorLine)

	if len(newI.Lead) == 0 && len(oldI.Lead) > 0 {
		m.addInsertion(lineIdx, indent, oldI.Lead, stackLead)
	}
	if newI.Trail == nil && oldI.Trail != nil {
		if m.trails == nil {
			m.trails = map[int]string{}
		}
		m.trails[lineIdx] = oldI.Trail.Text
	}
}

func (m *mergePlan) planMapGaps(oldM, newM *Node, entryMap map[*Entry]*Entry) {
	for _, g := range oldM.Gaps {
		beforeIdx, indent, ok := m.resolveMapGap(g, oldM, newM, entryMap)
		if ok {
			m.addInsertion(beforeIdx, indent, g.Comments, stackGap)
		}
	}
}

func (m *mergePlan) resolveMapGap(g *GapGroup, oldM, newM *Node, entryMap map[*Entry]*Entry) (int, int, bool) {
	if g.AnchorIndex >= 0 && g.AnchorIndex < len(oldM.Entries) {
		// Walk backward from the original anchor to the nearest sibling
		// that still exists in the new document (deleted anchor 顺延).
		for i := g.AnchorIndex; i >= 0; i-- {
			ne, ok := entryMap[oldM.Entries[i]]
			if !ok {
				continue
			}
			end := ne.Value.EndLine
			if end < ne.KeyLine {
				end = ne.KeyLine
			}
			// Insert after the anchor entry's last line: before slice index `end`.
			return end, m.lineIndent(ne.KeyLine), true
		}
	}
	if len(newM.Entries) == 0 {
		return 0, 0, false
	}
	first := newM.Entries[0]
	return first.KeyLine - 1, m.lineIndent(first.KeyLine), true
}

func (m *mergePlan) planSeqGaps(oldS, newS *Node, itemMap map[*Node]*Node) {
	for _, g := range oldS.Gaps {
		beforeIdx, indent, ok := m.resolveSeqGap(g, oldS, newS, itemMap)
		if ok {
			m.addInsertion(beforeIdx, indent, g.Comments, stackGap)
		}
	}
}

func (m *mergePlan) resolveSeqGap(g *GapGroup, oldS, newS *Node, itemMap map[*Node]*Node) (int, int, bool) {
	if g.AnchorIndex >= 0 && g.AnchorIndex < len(oldS.Items) {
		for i := g.AnchorIndex; i >= 0; i-- {
			ni, ok := itemMap[oldS.Items[i]]
			if !ok {
				continue
			}
			anchor := ni.DashLine
			if anchor == 0 {
				anchor = ni.Line
			}
			end := ni.EndLine
			if end < anchor {
				end = anchor
			}
			return end, m.lineIndent(anchor), true
		}
	}
	if len(newS.Items) == 0 {
		return 0, 0, false
	}
	first := newS.Items[0]
	anchor := first.DashLine
	if anchor == 0 {
		anchor = first.Line
	}
	return anchor - 1, m.lineIndent(anchor), true
}

func (m *mergePlan) lineIndent(lineNo int) int {
	if lineNo >= 1 && lineNo <= len(m.doc.Lines) {
		return m.doc.Lines[lineNo-1].Indent
	}
	return 0
}

// addInsertion records a transported comment block unless an identical block
// already exists at the target location in the new skeleton (duplicate
// avoidance for comments that survived in the new file).
func (m *mergePlan) addInsertion(beforeIdx, indent int, comments []*Comment, stack int) {
	if len(comments) == 0 {
		return
	}
	texts := make([]string, len(comments))
	for i, c := range comments {
		texts[i] = c.Text
	}
	if m.blockAlreadyNear(beforeIdx, texts) {
		return
	}
	m.insertions = append(m.insertions, insertion{
		beforeIdx: beforeIdx,
		indent:    indent,
		comments:  comments,
		stack:     stack,
	})
}

func (m *mergePlan) blockAlreadyNear(beforeIdx int, texts []string) bool {
	ls := m.doc.Lines
	need := len(texts)
	for i := 0; i+need <= len(ls); i++ {
		ok := true
		for k, t := range texts {
			ln := ls[i+k]
			if ln.Comment == nil || ln.Comment.Text != t {
				ok = false
				break
			}
		}
		if ok {
			dist := i - beforeIdx
			if dist < 0 {
				dist = -dist
			}
			if dist <= need+8 {
				return true
			}
		}
	}
	return false
}

func (m *mergePlan) render() string {
	sort.SliceStable(m.insertions, func(i, j int) bool {
		if m.insertions[i].beforeIdx != m.insertions[j].beforeIdx {
			return m.insertions[i].beforeIdx < m.insertions[j].beforeIdx
		}
		return m.insertions[i].stack < m.insertions[j].stack
	})

	src := string(m.doc.Source)
	eol := "\n"
	if strings.Contains(src, "\r\n") {
		eol = "\r\n"
	}
	finalNL := strings.HasSuffix(src, "\n")

	lines := make([]string, len(m.doc.Lines))
	for i, ln := range m.doc.Lines {
		lines[i] = ln.Raw
	}

	byIdx := map[int][]insertion{}
	var atEnd []insertion
	for _, ins := range m.insertions {
		if ins.beforeIdx >= len(lines) {
			atEnd = append(atEnd, ins)
		} else {
			byIdx[ins.beforeIdx] = append(byIdx[ins.beforeIdx], ins)
		}
	}

	var out []string
	emitInsertions := func(ins []insertion) {
		for _, in := range ins {
			pad := strings.Repeat(" ", in.indent)
			for _, c := range in.comments {
				out = append(out, pad+c.Text)
			}
		}
	}

	for i, line := range lines {
		emitInsertions(byIdx[i])
		if t, ok := m.trails[i]; ok {
			line = strings.TrimRight(line, " \t\r") + "  " + t
		}
		out = append(out, line)
	}
	emitInsertions(atEnd)

	result := strings.Join(out, eol)
	if finalNL {
		result += eol
	}
	return result
}
