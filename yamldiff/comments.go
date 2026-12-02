package yamldiff

// commentRun is a maximal consecutive run of comment-only physical lines.
type commentRun struct {
	comments []*Comment
	startNo  int
	endNo    int
}

// attachComments assigns parsed comments to nodes, entries or container gap
// groups using line adjacency and the tree's source spans. This is the only
// place comment positions are resolved; the parser itself only records lines.
func attachComments(doc *Document) error {
	dashItem := map[int]*Node{}
	keyEntry := map[int]*Entry{}
	walkAnchors(doc.Root, dashItem, keyEntry)

	// Trailing comments on code lines. Dash lines belong to the sequence
	// item (which may be an inline mapping); other key lines belong to the
	// mapping entry.
	for _, ln := range doc.Lines {
		if ln.Comment == nil || ln.CommentOnly {
			continue
		}
		if it, ok := dashItem[ln.No]; ok {
			it.Trail = ln.Comment
			continue
		}
		if e, ok := keyEntry[ln.No]; ok {
			e.Trail = ln.Comment
			continue
		}
		if doc.Root != nil && doc.Root.Kind == ScalarNode && doc.Root.Line == ln.No {
			doc.Root.Trail = ln.Comment
		}
	}

	// Group consecutive comment-only lines.
	var runs []*commentRun
	for i := 0; i < len(doc.Lines); {
		ln := doc.Lines[i]
		if !ln.CommentOnly {
			i++
			continue
		}
		r := &commentRun{startNo: ln.No}
		for i < len(doc.Lines) && doc.Lines[i].CommentOnly {
			r.comments = append(r.comments, doc.Lines[i].Comment)
			r.endNo = doc.Lines[i].No
			i++
		}
		runs = append(runs, r)
	}

	// A run whose last line is immediately above an anchor line is a tight
	// lead comment of that node/entry.
	var gapRuns []*commentRun
	for _, r := range runs {
		target := r.endNo + 1
		attached := false
		if target <= len(doc.Lines) {
			if it, ok := dashItem[target]; ok {
				it.Lead = r.comments
				attached = true
			} else if e, ok := keyEntry[target]; ok {
				e.Lead = r.comments
				attached = true
			} else if doc.Root != nil && doc.Root.Kind == ScalarNode && doc.Root.Line == target {
				doc.Root.Lead = r.comments
				attached = true
			}
		}
		if !attached {
			gapRuns = append(gapRuns, r)
		}
	}

	assignGapRuns(doc.Root, doc.Lines, gapRuns)
	return nil
}

func walkAnchors(n *Node, dashItem map[int]*Node, keyEntry map[int]*Entry) {
	if n == nil {
		return
	}
	if n.DashLine != 0 {
		dashItem[n.DashLine] = n
	}
	for _, e := range n.Entries {
		keyEntry[e.KeyLine] = e
		walkAnchors(e.Value, dashItem, keyEntry)
	}
	for _, it := range n.Items {
		walkAnchors(it, dashItem, keyEntry)
	}
}

type childSpan struct {
	anchorLine int
	endLine    int
	container  *Node // child container to recurse into, if any
}

// assignGapRuns routes floating comment runs to the deepest container whose
// direct-child spans contain them and records the preceding-sibling anchor.
// A trailing run after the last sibling that is indented deeper than that
// sibling's marker is routed into the sibling's container (an end-of-container
// comment inside a nested block).
func assignGapRuns(n *Node, lines []*LineInfo, runs []*commentRun) {
	if n == nil || (n.Kind != MapNode && n.Kind != SeqNode) || len(runs) == 0 {
		return
	}

	var children []childSpan
	if n.Kind == MapNode {
		for _, e := range n.Entries {
			end := e.Value.EndLine
			if end < e.KeyLine {
				end = e.KeyLine
			}
			children = append(children, childSpan{
				anchorLine: e.KeyLine,
				endLine:    end,
				container:  asContainer(e.Value),
			})
		}
	} else {
		for _, it := range n.Items {
			anchor := it.DashLine
			if anchor == 0 {
				anchor = it.Line
			}
			end := it.EndLine
			if end < anchor {
				end = anchor
			}
			children = append(children, childSpan{
				anchorLine: anchor,
				endLine:    end,
				container:  asContainer(it),
			})
		}
	}

	var mine []*commentRun
	routed := map[int][]*commentRun{}
	for _, r := range runs {
		chosen := -1
		for ci, ch := range children {
			if r.startNo >= ch.anchorLine && r.endNo <= ch.endLine {
				chosen = ci
				break
			}
		}
		if chosen >= 0 && children[chosen].container != nil {
			routed[chosen] = append(routed[chosen], r)
			continue
		}

		anchorIdx := -1
		for ci, ch := range children {
			if ch.anchorLine < r.startNo {
				anchorIdx = ci
			} else {
				break
			}
		}
		// End-of-container trailing comment: if it sits deeper than the last
		// sibling's marker and that sibling is itself a container, hand the
		// run to that container for finer attribution.
		if anchorIdx >= 0 && anchorIdx == len(children)-1 &&
			children[anchorIdx].container != nil && runIndent(r) > lineIndentOf(lines, children[anchorIdx].anchorLine) {
			routed[anchorIdx] = append(routed[anchorIdx], r)
			continue
		}
		mine = append(mine, r)
	}

	for _, r := range mine {
		anchorIdx := -1
		for ci, ch := range children {
			if ch.anchorLine < r.startNo {
				anchorIdx = ci
			} else {
				break
			}
		}
		n.Gaps = append(n.Gaps, &GapGroup{
			Comments:    r.comments,
			AnchorIndex: anchorIdx,
			StartLine:   r.startNo,
			EndLine:     r.endNo,
		})
	}

	for ci, rs := range routed {
		assignGapRuns(children[ci].container, lines, rs)
	}
}

func runIndent(r *commentRun) int {
	if len(r.comments) == 0 {
		return 0
	}
	// A comment-only line contains only leading whitespace then '#', so the
	// '#' 1-based column minus one is the indentation width.
	return r.comments[0].Column - 1
}

func lineIndentOf(lines []*LineInfo, lineNo int) int {
	if lineNo >= 1 && lineNo <= len(lines) {
		return lines[lineNo-1].Indent
	}
	return 0
}

func asContainer(n *Node) *Node {
	if n != nil && (n.Kind == MapNode || n.Kind == SeqNode) {
		return n
	}
	return nil
}
