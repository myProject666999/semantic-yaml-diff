package yamldiff

import (
	"strings"
	"testing"
)

func mustParseDoc(t *testing.T, src string) *Document {
	t.Helper()
	d, err := Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse(%q) unexpected error: %v", src, err)
	}
	return d
}

func parseErr(t *testing.T, src string) *ParseError {
	t.Helper()
	_, err := Parse([]byte(src))
	if err == nil {
		t.Fatalf("Parse(%q) expected error", src)
	}
	pe, ok := err.(*ParseError)
	if !ok {
		t.Fatalf("expected *ParseError, got %T: %v", err, err)
	}
	if pe.Line <= 0 || pe.Column <= 0 {
		t.Errorf("ParseError missing position: %+v", pe)
	}
	return pe
}

func TestParseBlockMapAndSeq(t *testing.T) {
	d := mustParseDoc(t, `name: web
port: 80
tags:
  - a
  - b
`)
	root := d.Root
	if root.Kind != MapNode || len(root.Entries) != 3 {
		t.Fatalf("root = %v entries=%d", root.Kind, len(root.Entries))
	}
	if got := keyPathText(root.Entries[0].Key); got != "name" {
		t.Fatalf("first key = %q", got)
	}
	if root.Entries[0].Value.V.Str != "web" {
		t.Fatalf("name value = %q", root.Entries[0].Value.V.Str)
	}
	if root.Entries[1].Value.V.Type != TypeInt || root.Entries[1].Value.V.Int.String() != "80" {
		t.Fatalf("port value = %+v", root.Entries[1].Value.V)
	}
	tags := root.Entries[2].Value
	if tags.Kind != SeqNode || len(tags.Items) != 2 {
		t.Fatalf("tags = %+v", tags)
	}
	if tags.Items[0].V.Str != "a" || tags.Items[1].V.Str != "b" {
		t.Fatalf("tag items = %q %q", tags.Items[0].V.Str, tags.Items[1].V.Str)
	}
}

func TestParseSequenceOfMapsAlignments(t *testing.T) {
	// Dash-indented and same-indent-as-key styles must both work.
	src2 := `containers:
- name: web
  port: 80
- name: sidecar
  port: 8080
`
	d := mustParseDoc(t, src2)
	seq := d.Root.Entries[0].Value
	if seq.Kind != SeqNode || len(seq.Items) != 2 {
		t.Fatalf("seq items = %d", len(seq.Items))
	}
	first := seq.Items[0]
	if first.Kind != MapNode || first.DashLine != 2 {
		t.Fatalf("first item kind=%v dashLine=%d", first.Kind, first.DashLine)
	}
	if len(first.Entries) != 2 {
		t.Fatalf("first item entries = %d", len(first.Entries))
	}
	if keyPathText(first.Entries[0].Key) != "name" || first.Entries[0].Value.V.Str != "web" {
		t.Fatalf("first entry wrong: %+v", first.Entries[0])
	}
	if keyPathText(first.Entries[1].Key) != "port" || first.Entries[1].Value.V.Int.String() != "80" {
		t.Fatalf("second entry wrong: %+v", first.Entries[1])
	}
	// Source extent covers the aligned lines.
	if first.EndLine != 3 {
		t.Fatalf("first EndLine = %d, want 3", first.EndLine)
	}
}

func TestParseFlowEquivalence(t *testing.T) {
	// Flow sequence vs block sequence are semantically equal.
	flow := mustParseDoc(t, `tags: [a, b, c]`)
	block := mustParseDoc(t, "tags:\n  - a\n  - b\n  - c\n")
	c, _, err := DiffDetailed(flow, block)
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 0 {
		t.Fatalf("flow vs block seq diff = %v", c)
	}

	// Flow mapping vs block mapping, quoted/unquoted keys.
	fm := mustParseDoc(t, `{x: 1, "y": two, 'z': true}`)
	bm := mustParseDoc(t, "x: 1\ny: two\nz: true\n")
	c, _, err = DiffDetailed(fm, bm)
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 0 {
		t.Fatalf("flow vs block map diff = %v", c)
	}

	// Nested flow.
	nested := mustParseDoc(t, `spec: {ports: [80, 443], host: "localhost"}`)
	if got := nested.Root.Entries[0].Value.Entries[0].Value; got.Kind != SeqNode || len(got.Items) != 2 {
		t.Fatalf("nested flow seq wrong: %+v", got)
	}
}

func TestParseCommentAttachment(t *testing.T) {
	src := "# top lead\ncontainers:\n  # web lead\n  - name: web # web trail\n    port: 80\n  # gap after web\n  # gap line two\n\n  # sidecar lead\n  - name: sidecar\n"
	d := mustParseDoc(t, src)
	rootMap := d.Root
	cont := rootMap.Entries[0]
	// "# top lead" sits immediately above the `containers:` key -> entry lead.
	if len(cont.Lead) != 1 || cont.Lead[0].Text != "# top lead" {
		t.Fatalf("containers lead = %+v", cont.Lead)
	}
	seq := cont.Value
	web := seq.Items[0]
	if len(web.Lead) != 1 || web.Lead[0].Text != "# web lead" {
		t.Fatalf("web lead = %+v", web.Lead)
	}
	if web.Trail == nil || web.Trail.Text != "# web trail" || web.Trail.Column == 0 {
		t.Fatalf("web trail = %+v", web.Trail)
	}
	// Regression: the trailing comment on the dash line must not become part
	// of the inline mapping's first scalar value.
	nameEntry := web.Entries[0]
	if keyPathText(nameEntry.Key) != "name" || nameEntry.Value.V.Str != "web" {
		t.Fatalf("dash-line inline value corrupted by comment: key=%q value=%+v",
			keyPathText(nameEntry.Key), nameEntry.Value.V)
	}
	side := seq.Items[1]
	if len(side.Lead) != 1 || side.Lead[0].Text != "# sidecar lead" {
		t.Fatalf("sidecar lead = %+v", side.Lead)
	}
	// The two-line run separated from sidecar by a blank line is a gap group
	// anchored after web (AnchorIndex 0).
	if len(seq.Gaps) != 1 {
		t.Fatalf("seq gaps = %d (%+v)", len(seq.Gaps), seq.Gaps)
	}
	g := seq.Gaps[0]
	if g.AnchorIndex != 0 || len(g.Comments) != 2 {
		t.Fatalf("gap = %+v", g)
	}
	if g.Comments[0].Text != "# gap after web" || g.Comments[1].Text != "# gap line two" {
		t.Fatalf("gap texts = %+v", g.Comments)
	}
}

func TestParseGapAnchorWithDeletedAndNested(t *testing.T) {
	// Gap inside the outer map after the `inner` entry whose subtree ends
	// before the gap line; anchor must be the outer sibling, not the nested key.
	src := `outer:
  inner:
    a: 1
  # outer gap after inner

outer2: 2
`
	d := mustParseDoc(t, src)
	root := d.Root
	if len(root.Gaps) != 1 {
		t.Fatalf("root gaps = %+v", root.Gaps)
	}
	g := root.Gaps[0]
	if g.AnchorIndex != 0 {
		t.Fatalf("gap anchor = %d, want 0 (outer/inner entry)", g.AnchorIndex)
	}
	// The inner map itself has no gaps.
	inner := root.Entries[0].Value
	if len(inner.Gaps) != 0 {
		t.Fatalf("inner gaps = %+v", inner.Gaps)
	}
}

func TestParseUnsupportedFeaturesHavePositionsAndNoSourceEcho(t *testing.T) {
	cases := []struct {
		src      string
		line     int
		col      int
		contains string // a distinctive source token that must NOT appear in the error
	}{
		{"a:\n  - &secret-anchor x\n", 2, 5, "secret-anchor"},
		{"a: *alias-token\n", 1, 4, "alias-token"},
		{"a: !!custom-tag 1\n", 1, 4, "custom-tag"},
		{"---\na: 1\n", 1, 1, "---"},
		{"a: |\n  block content\n", 1, 4, "block content"},
		{"a: >-\n  folded\n", 1, 4, "folded"},
	}
	for _, tc := range cases {
		pe := parseErr(t, tc.src)
		if pe.Line != tc.line || pe.Column != tc.col {
			t.Errorf("error position = %d:%d, want %d:%d for %q", pe.Line, pe.Column, tc.line, tc.col, tc.src)
		}
		msg := pe.Error()
		if strings.Contains(msg, tc.contains) {
			t.Errorf("error message echoes source token %q: %s", tc.contains, msg)
		}
	}
}

func TestParseMalformedQuotesAndFlow(t *testing.T) {
	for _, src := range []string{`a: "unterminated`, "a: 'unterminated", `a: [1, 2`, `a: {x: 1`} {
		pe := parseErr(t, src)
		if pe.Reason == "" {
			t.Errorf("empty reason for %q", src)
		}
	}
}

func TestParseEmptyDocument(t *testing.T) {
	d := mustParseDoc(t, "")
	if d.Root.Kind != ScalarNode || d.Root.V.Type != TypeNull {
		t.Fatalf("empty root = %+v", d.Root)
	}
	d2 := mustParseDoc(t, "\n\n")
	if d2.Root.V.Type != TypeNull {
		t.Fatal("blank-only document should be null")
	}
}

func TestParsePlainHashRules(t *testing.T) {
	// '#' without preceding whitespace is part of a plain scalar.
	d := mustParseDoc(t, `image: nginx#1.25`)
	if got := d.Root.Entries[0].Value.V.Str; got != "nginx#1.25" {
		t.Fatalf("plain hash scalar = %q", got)
	}
	// A real trailing comment is stripped.
	d = mustParseDoc(t, `image: nginx:1.25 # production`)
	if got := d.Root.Entries[0].Value.V.Str; got != "nginx:1.25" {
		t.Fatalf("trailing comment not stripped: %q", got)
	}
	if d.Root.Entries[0].Trail == nil || d.Root.Entries[0].Trail.Text != "# production" {
		t.Fatalf("trail = %+v", d.Root.Entries[0].Trail)
	}
}
