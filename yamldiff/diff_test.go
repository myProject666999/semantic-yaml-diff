package yamldiff

import (
	"reflect"
	"strings"
	"testing"
)

func diffTexts(t *testing.T, old, new string, opts ...Option) ([]Change, []Warning) {
	t.Helper()
	c, w, err := DiffText(old, new, opts...)
	if err != nil {
		t.Fatalf("DiffText error: %v", err)
	}
	return c, w
}

func sig(changes []Change) []string {
	out := make([]string, 0, len(changes))
	for _, c := range changes {
		out = append(out, string(c.Kind)+" "+c.Path)
	}
	return out
}

func TestMotivatingContainersMoveAndPortEquality(t *testing.T) {
	old := `containers:
  - name: web
    port: 080
    image: nginx:1.25
  - name: sidecar
    port: 8080
    image: fluentd:1
`
	new := `containers:
  - name: sidecar
    port: 8080
    image: fluentd:1
  - name: web
    port: 80
    image: nginx:1.25
`
	changes, warns := diffTexts(t, old, new)
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings: %+v", warns)
	}
	want := []string{"move containers[name=sidecar]"}
	if got := sig(changes); !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
	mv := changes[0]
	if mv.OldIndex != 1 || mv.NewIndex != 0 {
		t.Fatalf("move indices = %d -> %d, want 1 -> 0", mv.OldIndex, mv.NewIndex)
	}
	// The port rewrite 080 -> 80 must not produce a change.
	if strings.Contains(FormatChange(mv), "port") {
		t.Fatalf("move line should not mention port: %s", FormatChange(mv))
	}
}

func TestLCSTieBreakExamples(t *testing.T) {
	// Each label is the value of the default "name" key in an items list.
	cases := []struct {
		oldOrder string
		newOrder string
		moved    []string // identity names reported as moves
	}{
		{"abcd", "bcda", []string{"a"}},
		{"abcd", "cabd", []string{"c"}},
		{"ab", "ba", []string{"b"}}, // lex-smallest retained old sequence [0]
		{"abcde", "edcba", []string{"b", "c", "d", "e"}},
		{"abcdef", "fabcde", []string{"f"}},
	}
	for _, tc := range cases {
		old := seqDoc(tc.oldOrder)
		new := seqDoc(tc.newOrder)
		changes, _ := diffTexts(t, old, new)
		var moved []string
		for _, c := range changes {
			if c.Kind == KindMove {
				moved = append(moved, matchName(c.Path))
			}
		}
		if !reflect.DeepEqual(moved, tc.moved) {
			t.Errorf("%s -> %s: moved = %v, want %v (all changes: %v)",
				tc.oldOrder, tc.newOrder, moved, tc.moved, sig(changes))
		}
	}
}

func seqDoc(labels string) string {
	var b strings.Builder
	b.WriteString("items:\n")
	for _, r := range labels {
		b.WriteString("  - name: ")
		b.WriteRune(r)
		b.WriteByte('\n')
	}
	return b.String()
}

func matchName(path string) string {
	// Extract the value inside [name=...] (test helper only).
	start := strings.Index(path, "[name=")
	if start < 0 {
		return path
	}
	rest := path[start+len("[name="):]
	end := strings.IndexByte(rest, ']')
	return rest[:end]
}

func TestPortsConcreteExample(t *testing.T) {
	old := `spec:
  ports:
    - name: http
      containerPort: 8080
    - name: metrics
      containerPort: 9090
`
	new := `spec:
  ports:
    - name: http
      containerPort: 8080
    - name: metrics
      containerPort: 9091
    - name: admin
      containerPort: 80
`
	changes, warns := diffTexts(t, old, new)
	if len(warns) != 0 {
		t.Fatalf("warnings: %+v", warns)
	}
	want := []string{
		"change spec.ports[name=metrics].containerPort",
		"add spec.ports[name=admin]",
	}
	if got := sig(changes); !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
	c0 := changes[0]
	if c0.Old.V.Raw != "9090" || c0.New.V.Raw != "9091" {
		t.Fatalf("values = %v -> %v", c0.Old.V.Raw, c0.New.V.Raw)
	}
	if changes[1].Kind != KindAdd || changes[1].New == nil || changes[1].New.Kind != MapNode {
		t.Fatalf("admin add not a map node: %+v", changes[1])
	}
	for _, c := range changes {
		if c.Kind == KindMove {
			t.Fatalf("unexpected move: %s", c.Path)
		}
	}
}

func TestCustomKeyRuleByPathPattern(t *testing.T) {
	old := `spec:
  ports:
    - protocol: tcp
      containerPort: 9090
      target: old
    - protocol: tcp
      containerPort: 9091
      target: keep
`
	new := `spec:
  ports:
    - protocol: tcp
      containerPort: 9090
      target: new
    - protocol: tcp
      containerPort: 9091
      target: keep2
`
	// With the rule, identity is containerPort (stable), so only inner
	// field changes are reported and paths use [containerPort=...].
	changes, warns := diffTexts(t, old, new,
		WithKeyRules(KeyRule{Pattern: "spec.ports", Key: "containerPort"}))
	if len(warns) != 0 {
		t.Fatalf("unexpected warnings: %+v", warns)
	}
	want := []string{
		"change spec.ports[containerPort=9090].target",
		"change spec.ports[containerPort=9091].target",
	}
	if got := sig(changes); !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}

	// Without the rule, default key "name" is absent -> positional
	// comparison. Missing-key fallback is silent (warnings are reserved for
	// the duplicate-key case).
	changes2, warns2 := diffTexts(t, old, new)
	if len(warns2) != 0 {
		t.Fatalf("missing-key fallback should be silent, got %+v", warns2)
	}
	if len(changes2) != 2 {
		t.Fatalf("positional fallback changes = %v", sig(changes2))
	}
	for _, c := range changes2 {
		if !strings.HasPrefix(c.Path, "spec.ports[") || !strings.Contains(c.Path, ".target") {
			t.Fatalf("unexpected positional path: %s", c.Path)
		}
	}
}

func TestDuplicateKeyFallsBackToIndex(t *testing.T) {
	old := `items:
  - name: db
    size: small
  - name: db
    size: large
`
	new := `items:
  - name: db
    size: medium
`
	changes, warns := diffTexts(t, old, new)
	if len(warns) != 1 || warns[0].Code != "key-fallback" {
		t.Fatalf("warnings = %+v", warns)
	}
	want := []string{
		"change items[0].size",
		"delete items[1]",
	}
	if got := sig(changes); !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %v, want %v", got, want)
	}
}

func TestFallbackPerListIsIndependent(t *testing.T) {
	// One list has duplicate names (fallback); a sibling list stays keyed.
	old := `bad:
  - name: x
  - name: x
good:
  - name: a
    v: 1
  - name: b
    v: 2
`
	new := `bad:
  - name: x
good:
  - name: a
    v: 1
  - name: b
    v: 3
`
	changes, warns := diffTexts(t, old, new)
	// Exactly one warning, for `bad` only.
	if len(warns) != 1 || warns[0].Path != "bad" {
		t.Fatalf("warnings = %+v", warns)
	}
	var paths []string
	for _, c := range changes {
		paths = append(paths, string(c.Kind)+" "+c.Path)
	}
	joined := strings.Join(paths, "\n")
	if !strings.Contains(joined, "change good[name=b].v") {
		t.Errorf("sibling list should stay keyed: %s", joined)
	}
	if !strings.Contains(joined, "delete bad[1]") {
		t.Errorf("bad list should use indices: %s", joined)
	}
}

func TestScalarTypeChanges(t *testing.T) {
	cases := []struct {
		old, new string
		changed  bool
	}{
		{"a: 080\n", "a: 80\n", false},
		{"a: 0x1F\n", "a: 31\n", false},
		{"a: 0o10\n", "a: 8\n", false},
		{"a: 1\n", "a: 1.0\n", true},
		{"a: 1\n", `a: "1"` + "\n", true},
		{"a: true\n", "a: True\n", false},
		{"a: yes\n", "a: true\n", true},
		{"a: ~\n", "a: null\n", false},
		{"a: null\n", "a: \n", false},
		{"a: 9090\n", "a: 9091\n", true},
		{"a: 1.5\n", "a: 1.5\n", false},
	}
	for _, tc := range cases {
		changes, _ := diffTexts(t, tc.old, tc.new)
		hasChange := len(changes) > 0
		if hasChange != tc.changed {
			t.Errorf("old=%q new=%q: changes=%v, want changed=%v", tc.old, tc.new, sig(changes), tc.changed)
		}
	}
}

func TestMapKeyOrderAndQuotingDoNotMatter(t *testing.T) {
	old := `b: 2
a: 1
c: {d: 4, e: 5}
`
	new := `a: 1
"b": 2
c:
  e: 5
  d: 4
`
	changes, _ := diffTexts(t, old, new)
	if len(changes) != 0 {
		t.Fatalf("key order/quote differences must not report changes: %v", sig(changes))
	}
}

func TestPathEscapingSpecialKeys(t *testing.T) {
	old := `"a.b": 1
`
	new := `"a.b": 2
`
	changes, _ := diffTexts(t, old, new)
	if len(changes) != 1 || changes[0].Path != "['a.b']" {
		t.Fatalf("dotted key path = %+v", changes)
	}

	old2 := "my key: 1\n"
	new2 := "my key: 2\n"
	c2, _ := diffTexts(t, old2, new2)
	if c2[0].Path != "['my key']" {
		t.Fatalf("space key path = %q", c2[0].Path)
	}

	old3 := "a[b]: 1\n"
	new3 := "a[b]: 2\n"
	c3, _ := diffTexts(t, old3, new3)
	if c3[0].Path != "['a[b]']" {
		t.Fatalf("bracket key path = %q", c3[0].Path)
	}

	// Nested special key under a normal path.
	old4 := "spec:\n  \"x.y\": 1\n"
	new4 := "spec:\n  \"x.y\": 2\n"
	c4, _ := diffTexts(t, old4, new4)
	if c4[0].Path != "spec['x.y']" {
		t.Fatalf("nested special path = %q", c4[0].Path)
	}
}

func TestAddDeleteAtPaths(t *testing.T) {
	old := `a: 1
gone:
  x: 1
`
	new := `a: 1
added: 2
keep:
  y: 3
`
	changes, _ := diffTexts(t, old, new)
	want := map[string]Kind{
		"delete gone": KindDelete,
		"add added":   KindAdd,
		"add keep":    KindAdd,
	}
	if len(changes) != len(want) {
		t.Fatalf("changes = %v", sig(changes))
	}
	for _, c := range changes {
		key := string(c.Kind) + " " + c.Path
		if _, ok := want[key]; !ok {
			t.Errorf("unexpected change %s (formatted: %s)", key, FormatChange(c))
		}
	}
}

func TestRedactionInFormattedOutput(t *testing.T) {
	secret := "S3cret-Literal-zzz-9f3k"
	old := "password: " + secret + "\n"
	new := "password: " + secret + "-rotated\n"
	changes, _ := diffTexts(t, old, new)
	if len(changes) != 1 {
		t.Fatalf("changes = %v", sig(changes))
	}
	c := changes[0]
	if !c.Sensitive {
		t.Fatal("password change must be marked sensitive")
	}
	line := FormatChange(c)
	if strings.Contains(line, secret) || strings.Contains(line, secret+"-rotated") {
		t.Fatalf("secret leaked into line: %s", line)
	}
	if !strings.Contains(line, redacted+" -> "+redacted) {
		t.Fatalf("both sides must be <redacted>: %s", line)
	}
	// JSON DTO also redacts.
	j := c.ToJSON()
	if strings.Contains(j.Old, secret) || strings.Contains(j.New, secret) || j.Old != redacted || j.New != redacted {
		t.Fatalf("JSON DTO not redacted: %+v", j)
	}
	// Other sensitive spellings.
	for _, key := range []string{"Secret", "TOKEN", "api_key", "private-key"} {
		cc, _ := diffTexts(t, key+": v1\n", key+": v2\n")
		if len(cc) != 1 || !cc[0].Sensitive || !strings.Contains(FormatChange(cc[0]), redacted) {
			t.Errorf("key %q not redacted: %+v", key, cc)
		}
	}
	// Non-sensitive key with a value resembling a secret is not redacted by name.
	cc, _ := diffTexts(t, "note: "+secret+"\n", "note: x\n")
	if cc[0].Sensitive {
		t.Fatal("note key must not be treated as sensitive")
	}
}

func TestDiffInverseOrientation(t *testing.T) {
	old := `containers:
  - name: web
    port: 080
  - name: sidecar
    port: 8080
`
	new := `containers:
  - name: sidecar
    port: 8080
  - name: web
    port: 80
  - name: admin
`
	fwd, _ := diffTexts(t, old, new)
	rev, _ := diffTexts(t, new, old)

	// add/delete/change changes have exact inverses with swapped direction.
	revByPathKind := map[string]Kind{}
	for _, c := range rev {
		revByPathKind[c.Path+"|"+string(c.Kind)] = c.Kind
	}
	for _, c := range fwd {
		var inv Kind
		switch c.Kind {
		case KindAdd:
			inv = KindDelete
		case KindDelete:
			inv = KindAdd
		case KindChange:
			inv = KindChange
		case KindMove:
			continue // see directional tie-break note below
		}
		key := c.Path + "|" + string(inv)
		if _, ok := revByPathKind[key]; !ok {
			t.Errorf("forward %s %s has no inverse %s", c.Kind, c.Path, key)
		}
	}

	// The lex-smallest LCS tie-break is defined relative to the OLD side of
	// each comparison, so reversal can designate the other endpoint as the
	// mover (ab->ba moves b; ba->ab moves a). Characterize that behavior.
	var fwdMoves, revMoves []string
	for _, c := range fwd {
		if c.Kind == KindMove {
			fwdMoves = append(fwdMoves, c.Path)
		}
	}
	for _, c := range rev {
		if c.Kind == KindMove {
			revMoves = append(revMoves, c.Path)
		}
	}
	if !reflect.DeepEqual(fwdMoves, []string{"containers[name=sidecar]"}) {
		t.Errorf("fwd moves = %v", fwdMoves)
	}
	if !reflect.DeepEqual(revMoves, []string{"containers[name=web]"}) {
		t.Errorf("rev moves = %v (directional tie-break)", revMoves)
	}
}

func TestSelfDiffEmpty(t *testing.T) {
	src := "a: 1\nb:\n  - x\n  - y\n"
	c, w, err := DiffText(src, src)
	if err != nil || len(c) != 0 || len(w) != 0 {
		t.Fatalf("self diff = changes %v warns %v err %v", c, w, err)
	}
}

func TestDuplicateMapKeysSelfDiffEmpty(t *testing.T) {
	// Duplicate mapping keys align by occurrence order; identical documents
	// must still diff empty (literal self-diff invariant).
	src := "a: 1\na: 2\nb: 3\n"
	c, _, err := DiffText(src, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 0 {
		t.Fatalf("duplicate-key map self diff = %v", sig(c))
	}
	// Two duplicate-key documents with the same occurrence order compare
	// field-by-field; a real value change at the second occurrence is seen.
	old := "a: 1\na: 2\n"
	new := "a: 1\na: 9\n"
	c2, _ := diffTexts(t, old, new)
	if len(c2) != 1 || c2[0].Kind != KindChange || c2[0].Path != "a" {
		t.Fatalf("duplicate map positional compare = %v", sig(c2))
	}
}
