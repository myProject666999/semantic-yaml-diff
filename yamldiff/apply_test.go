package yamldiff

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const applyOldContainers = `# 集群清单（旧版）
containers:
  # web 主服务，监听 80 端口
  - name: web
    port: 080
    image: nginx:1.25
  # sidecar 日志采集
  - name: sidecar
    port: 8080
    image: fluentd:1
`

// New version: sidecar moved ahead of web, port spelling normalized, and the
// regenerated file carries no comments. Apply must move the old comments with
// the item identities.
const applyNewContainersStripped = `containers:
  - name: sidecar
    port: 8080
    image: fluentd:1
  - name: web
    port: 80
    image: nginx:1.25
`

func TestApplyTransportsCommentsWithMovedIdentity(t *testing.T) {
	merged, err := ApplyText(applyOldContainers, applyNewContainersStripped)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("merged output:\n%s", merged)

	lines := strings.Split(merged, "\n")
	// Find the line indexes of comments and item names in output order.
	idx := func(sub string) int {
		for i, l := range lines {
			if strings.Contains(l, sub) {
				return i
			}
		}
		return -1
	}
	sideComment := idx("# sidecar 日志采集")
	sideItem := idx("- name: sidecar")
	webComment := idx("# web 主服务")
	webItem := idx("- name: web")
	if sideComment < 0 || sideItem < 0 || webComment < 0 || webItem < 0 {
		t.Fatalf("missing comment/item in merged:\n%s", merged)
	}
	if !(sideComment < sideItem && sideItem < webComment && webComment < webItem) {
		t.Fatalf("order wrong: sideComment=%d sideItem=%d webComment=%d webItem=%d\n%s",
			sideComment, sideItem, webComment, webItem, merged)
	}
	// Comments must be indented at the item indentation (2 spaces).
	for _, l := range lines {
		if strings.Contains(l, "# sidecar 日志采集") && !strings.HasPrefix(l, "  #") {
			t.Errorf("transported comment bad indentation: %q", l)
		}
	}

	// Path 1: merged re-parsed diffs against the new document -> empty.
	mdoc := mustParseDoc(t, merged)
	ndoc := mustParseDoc(t, applyNewContainersStripped)
	c, w, err := DiffDetailed(mdoc, ndoc)
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 0 || len(w) != 0 {
		t.Fatalf("merged vs new diff = %v warnings %v", sig(c), w)
	}

	// Path 2: Diff(old, merged) reports the same changes as Diff(old, new).
	first, _, _ := DiffText(applyOldContainers, applyNewContainersStripped)
	second, _, _ := DiffText(applyOldContainers, merged)
	if !reflect.DeepEqual(formatLines(first), formatLines(second)) {
		t.Fatalf("diff(old,merged) != diff(old,new)\nfirst=%v\nsecond=%v",
			formatLines(first), formatLines(second))
	}
	wantFirst := []string{"移动 [move] containers[name=sidecar]: index 1 -> 0"}
	if got := formatLines(first); !reflect.DeepEqual(got, wantFirst) {
		t.Fatalf("first diff lines = %v, want %v", got, wantFirst)
	}

	// Path 3: Apply(old, old) is byte-identical to old.
	same, err := ApplyText(applyOldContainers, applyOldContainers)
	if err != nil {
		t.Fatal(err)
	}
	if same != applyOldContainers {
		t.Fatalf("Apply(old,old) not byte-identical")
	}
}

func formatLines(changes []Change) []string {
	out := make([]string, 0, len(changes))
	for _, c := range changes {
		out = append(out, FormatChange(c))
	}
	return out
}

func TestApplyNewCommentsWinIndependently(t *testing.T) {
	old := `items:
  # old lead for a
  - name: a
    v: 1 # old trail
`
	new := `items:
  # new lead for a
  - name: a
    v: 2 # new trail
`
	merged, err := ApplyText(old, new)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(merged, "# old lead for a") || strings.Contains(merged, "# old trail") {
		t.Fatalf("new-side comments must win; merged:\n%s", merged)
	}
	if !strings.Contains(merged, "# new lead for a") || !strings.Contains(merged, "# new trail") {
		t.Fatalf("new comments must be preserved; merged:\n%s", merged)
	}
	// Semantics follow new (v: 2).
	c, _, _ := DiffText(merged, new)
	if len(c) != 0 {
		t.Fatalf("merged must equal new semantically: %v", sig(c))
	}
}

func TestApplyCarriesMissingTrailAndLeadSeparately(t *testing.T) {
	old := `items:
  - name: a
    v: 1 # old field trail
  # item b lead
  - name: b # b trail
    v: 2
`
	new := `items:
  - name: a
    v: 1
  - name: b
    v: 2
`
	merged, err := ApplyText(old, new)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(merged, "v: 1  # old field trail") {
		t.Errorf("entry trail not transported:\n%s", merged)
	}
	if !strings.Contains(merged, "# item b lead") {
		t.Errorf("item lead not transported:\n%s", merged)
	}
	if !strings.Contains(merged, "- name: b  # b trail") {
		t.Errorf("item dash trail not transported:\n%s", merged)
	}
	c, _, _ := DiffText(merged, new)
	if len(c) != 0 {
		t.Fatalf("semantic diff non-empty: %v", sig(c))
	}
}

func TestApplyDropsDeletedNodeComments(t *testing.T) {
	old := `items:
  # keep me
  - name: keep
    v: 1
  # gone comment
  - name: gone
    v: 2
`
	new := `items:
  - name: keep
    v: 1
`
	merged, err := ApplyText(old, new)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(merged, "gone comment") {
		t.Errorf("deleted node comment must be removed:\n%s", merged)
	}
	if !strings.Contains(merged, "# keep me") {
		t.Errorf("surviving node comment should be transported:\n%s", merged)
	}
}

func TestApplyGapCommentsReanchorAndSkipDeletedAnchor(t *testing.T) {
	old := `items:
  - name: a
    v: 1
  # gap anchored after a
  # second gap line

  - name: b
    v: 2
  # gap whose anchor b is deleted

  - name: c
    v: 3
`
	// New keeps a and c, drops b; order a,c. The b-anchored gap must 顺延 to
	// the nearest surviving preceding sibling (a), and both gaps must appear
	// in the output (new has no gap comments).
	new := `items:
  - name: a
    v: 1
  - name: c
    v: 3
`
	merged, err := ApplyText(old, new)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("gap merged:\n%s", merged)
	if !strings.Contains(merged, "# gap anchored after a") {
		t.Errorf("a-anchored gap missing:\n%s", merged)
	}
	if !strings.Contains(merged, "# gap whose anchor b is deleted") {
		t.Errorf("deleted-anchor gap should re-anchor to nearest survivor:\n%s", merged)
	}
	// Both gap blocks must be located after the `a` item and before `c`.
	lines := strings.Split(merged, "\n")
	pos := func(sub string) int {
		for i, l := range lines {
			if strings.Contains(l, sub) {
				return i
			}
		}
		return -1
	}
	aItem := pos("- name: a")
	cItem := pos("- name: c")
	g1 := pos("# gap anchored after a")
	g2 := pos("# gap whose anchor b is deleted")
	if !(aItem < g1 && g1 < cItem && aItem < g2 && g2 < cItem) {
		t.Fatalf("gap placement wrong: a=%d g1=%d g2=%d c=%d\n%s", aItem, g1, g2, cItem, merged)
	}
	c, _, _ := DiffText(merged, new)
	if len(c) != 0 {
		t.Fatalf("merged vs new: %v", sig(c))
	}
}

func TestApplyByteIdentityRichInputs(t *testing.T) {
	inputs := map[string]string{
		"comments-block": applyOldContainers,
		"flow":           "a: [1, 2, {x: y}]\nb: {k: \"v\", n: 080}\n",
		"crlf":           "containers:\r\n  - name: web\r\n    port: 080\r\n",
		"no-final-nl":    "a: 1\nb: 2",
		"special-keys":   "['a.b']: 1\nmy key: x\n",
	}
	for name, src := range inputs {
		t.Run(name, func(t *testing.T) {
			got, err := ApplyText(src, src)
			if err != nil {
				t.Fatal(err)
			}
			if got != src {
				t.Fatalf("Apply(src,src) differs byte-wise:\n got=%q\nwant=%q", got, src)
			}
		})
	}
}

func TestApplyFileParseFailureKeepsOldOutput(t *testing.T) {
	dir := t.TempDir()
	oldPath := filepath.Join(dir, "old.yaml")
	newPath := filepath.Join(dir, "new.yaml")
	outPath := filepath.Join(dir, "out.yaml")
	if err := os.WriteFile(oldPath, []byte(applyOldContainers), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newPath, []byte("a: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sentinel := []byte("KEEP-ME-OLD-OUTPUT\n")
	if err := os.WriteFile(outPath, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	err := ApplyFile(oldPath, newPath, outPath)
	if err == nil {
		t.Fatal("expected parse error")
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("existing output was modified: %q", got)
	}
	// No temp files left behind.
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".yamldiff-merge-") {
			t.Errorf("temporary file left: %s", e.Name())
		}
	}

	// A missing input likewise must not create the output.
	missingOut := filepath.Join(dir, "missing-out.yaml")
	if err := ApplyFile(filepath.Join(dir, "nope.yaml"), newPath, missingOut); err == nil {
		t.Fatal("expected read error")
	}
	if _, err := os.Stat(missingOut); !os.IsNotExist(err) {
		t.Fatalf("output should not be created, stat err=%v", err)
	}

	// Successful apply writes a parseable merged file.
	goodNew := filepath.Join(dir, "good-new.yaml")
	if err := os.WriteFile(goodNew, []byte(applyNewContainersStripped), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ApplyFile(oldPath, goodNew, outPath); err != nil {
		t.Fatal(err)
	}
	merged, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(merged), "# sidecar 日志采集") {
		t.Fatalf("merged file missing transported comment:\n%s", merged)
	}
}

// genDoc is a tiny deterministic model of the supported subset used by the
// property/invariant test.
type genItem struct {
	name  string
	port  string
	image string
}

type genDoc struct {
	replicas     int
	items        []genItem
	fieldOrder   []string // order of per-item fields (name always first)
	withComments bool     // emit lead + trail comments on the old-style output
}

func emitGen(d *genDoc) string {
	var b strings.Builder
	b.WriteString("replicas: ")
	b.WriteString(itoa(d.replicas))
	b.WriteByte('\n')
	b.WriteString("containers:\n")
	for _, it := range d.items {
		if d.withComments {
			b.WriteString("  # lead comment for ")
			b.WriteString(it.name)
			b.WriteByte('\n')
		}
		b.WriteString("  - name: ")
		b.WriteString(it.name)
		if d.withComments {
			b.WriteString(" # trail note ")
			b.WriteString(it.name)
		}
		b.WriteByte('\n')
		for _, f := range d.fieldOrder {
			switch f {
			case "port":
				b.WriteString("    port: ")
				b.WriteString(it.port)
				b.WriteByte('\n')
			case "image":
				b.WriteString("    image: ")
				b.WriteString(it.image)
				b.WriteByte('\n')
			}
		}
	}
	return b.String()
}

var genNames = []string{"web", "sidecar", "db", "cache", "admin", "worker", "gateway", "metrics"}
var genPorts = []string{"80", "080", "8080", "9090", "0x50", "443", "9091"}
var genImages = []string{"nginx:1.25", "fluentd:1", "postgres:16", "redis:7", "app:v2"}

func TestApplySelfConsistencyRandomPairs(t *testing.T) {
	rng := rand.New(rand.NewSource(50099))
	for iter := 0; iter < 300; iter++ {
		old := &genDoc{replicas: rng.Intn(5) + 1, fieldOrder: []string{"port", "image"}}
		n := rng.Intn(5) + 1
		for i := 0; i < n; i++ {
			old.items = append(old.items, genItem{
				name:  genNames[rng.Intn(len(genNames))],
				port:  genPorts[rng.Intn(len(genPorts))],
				image: genImages[rng.Intn(len(genImages))],
			})
		}
		new := &genDoc{replicas: old.replicas, fieldOrder: old.fieldOrder}
		// Mutate: shuffle order, edit fields, add/remove/duplicate.
		new.items = append([]genItem(nil), old.items...)
		switch rng.Intn(6) {
		case 0: // shuffle
			rng.Shuffle(len(new.items), func(i, j int) { new.items[i], new.items[j] = new.items[j], new.items[i] })
		case 1: // edit a port spelling/value
			if len(new.items) > 0 {
				new.items[rng.Intn(len(new.items))].port = genPorts[rng.Intn(len(genPorts))]
			}
		case 2: // edit image
			if len(new.items) > 0 {
				new.items[rng.Intn(len(new.items))].image = genImages[rng.Intn(len(genImages))]
			}
		case 3: // add
			new.items = append(new.items, genItem{
				name:  genNames[rng.Intn(len(genNames))] + "-new",
				port:  genPorts[rng.Intn(len(genPorts))],
				image: genImages[rng.Intn(len(genImages))],
			})
		case 4: // remove
			if len(new.items) > 1 {
				rm := rng.Intn(len(new.items))
				new.items = append(new.items[:rm], new.items[rm+1:]...)
			}
		case 5: // duplicate a name (forces index fallback sometimes)
			if len(new.items) > 0 {
				cp := new.items[rng.Intn(len(new.items))]
				new.items = append(new.items, cp)
			}
		}
		if rng.Intn(2) == 0 {
			new.fieldOrder = []string{"image", "port"} // map key order irrelevant
		}
		if rng.Intn(3) == 0 {
			new.replicas = old.replicas + rng.Intn(3)
		}

		oldText := emitGen(old)
		newText := emitGen(new)

		first, warns1, err := DiffText(oldText, newText)
		if err != nil {
			t.Fatalf("iter %d Diff old/new: %v\nold:\n%s\nnew:\n%s", iter, err, oldText, newText)
		}
		merged, err := ApplyText(oldText, newText)
		if err != nil {
			t.Fatalf("iter %d Apply: %v", iter, err)
		}
		mdoc, err := Parse([]byte(merged))
		if err != nil {
			t.Fatalf("iter %d merged unparseable: %v\nmerged:\n%s", iter, err, merged)
		}
		ndoc := mustParseDoc(t, newText)
		empty, _, err := DiffDetailed(mdoc, ndoc)
		if err != nil {
			t.Fatalf("iter %d Diff(merged,new): %v", iter, err)
		}
		if len(empty) != 0 {
			t.Fatalf("iter %d Apply result differs from new: %v\nmerged:\n%s", iter, sig(empty), merged)
		}
		second, _, err := DiffText(oldText, merged)
		if err != nil {
			t.Fatalf("iter %d Diff(old,merged): %v", iter, err)
		}
		if !reflect.DeepEqual(formatLines(first), formatLines(second)) {
			t.Fatalf("iter %d inconsistency (warnings=%d)\nfirst=%v\nsecond=%v\nold:\n%s\nnew:\n%s\nmerged:\n%s",
				iter, len(warns1), formatLines(first), formatLines(second), oldText, newText, merged)
		}
		same, err := ApplyText(oldText, oldText)
		if err != nil || same != oldText {
			t.Fatalf("iter %d Apply(old,old) not identical (err=%v)", iter, err)
		}
	}
}

// TestApplySelfConsistencyRandomCommentPairs repeats the invariant check with
// comment-bearing old documents and comment-stripped, mutated new documents,
// exercising identity comment transport under shuffles/adds/deletes and
// duplicate-key fallback.
func TestApplySelfConsistencyRandomCommentPairs(t *testing.T) {
	rng := rand.New(rand.NewSource(5009902))
	for iter := 0; iter < 200; iter++ {
		old := &genDoc{replicas: rng.Intn(3) + 1, fieldOrder: []string{"port", "image"}, withComments: true}
		n := rng.Intn(4) + 1
		for i := 0; i < n; i++ {
			old.items = append(old.items, genItem{
				name:  genNames[rng.Intn(len(genNames))],
				port:  genPorts[rng.Intn(len(genPorts))],
				image: genImages[rng.Intn(len(genImages))],
			})
		}
		new := &genDoc{replicas: old.replicas, fieldOrder: old.fieldOrder, withComments: false}
		new.items = append([]genItem(nil), old.items...)
		switch rng.Intn(5) {
		case 0:
			rng.Shuffle(len(new.items), func(i, j int) { new.items[i], new.items[j] = new.items[j], new.items[i] })
		case 1:
			if len(new.items) > 0 {
				new.items[rng.Intn(len(new.items))].port = genPorts[rng.Intn(len(genPorts))]
			}
		case 2:
			new.items = append(new.items, genItem{
				name: genNames[rng.Intn(len(genNames))] + "-added", port: "80", image: "app:v2",
			})
		case 3:
			if len(new.items) > 1 {
				rm := rng.Intn(len(new.items))
				new.items = append(new.items[:rm], new.items[rm+1:]...)
			}
		case 4:
			if len(new.items) > 0 {
				new.items = append(new.items, new.items[rng.Intn(len(new.items))])
			}
		}
		if rng.Intn(2) == 0 {
			new.fieldOrder = []string{"image", "port"}
		}

		oldText := emitGen(old)
		newText := emitGen(new)

		first, _, err := DiffText(oldText, newText)
		if err != nil {
			t.Fatalf("iter %d diff: %v\nold:\n%s", iter, err, oldText)
		}
		merged, err := ApplyText(oldText, newText)
		if err != nil {
			t.Fatalf("iter %d apply: %v", iter, err)
		}
		mdoc, err := Parse([]byte(merged))
		if err != nil {
			t.Fatalf("iter %d merged unparseable: %v\nmerged:\n%s", iter, err, merged)
		}
		empty, _, err := DiffDetailed(mdoc, mustParseDoc(t, newText))
		if err != nil {
			t.Fatalf("iter %d diff merged/new: %v", iter, err)
		}
		if len(empty) != 0 {
			t.Fatalf("iter %d merged != new: %v\nmerged:\n%s", iter, sig(empty), merged)
		}
		second, _, err := DiffText(oldText, merged)
		if err != nil {
			t.Fatalf("iter %d diff old/merged: %v", iter, err)
		}
		if !reflect.DeepEqual(formatLines(first), formatLines(second)) {
			t.Fatalf("iter %d report mismatch\nfirst=%v\nsecond=%v\nmerged:\n%s",
				iter, formatLines(first), formatLines(second), merged)
		}
	}
}

func TestApplyRootScalarComments(t *testing.T) {
	old := "# root lead\nhello # root trail\n"
	new := "world\n"
	merged, err := ApplyText(old, new)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(merged, "# root lead\nworld") {
		t.Errorf("root lead not transported above new scalar:\n%s", merged)
	}
	if !strings.Contains(merged, "world  # root trail") {
		t.Errorf("root trail not transported:\n%s", merged)
	}
	c, _, err := DiffText(merged, new)
	if err != nil || len(c) != 0 {
		t.Fatalf("merged vs new = %v err=%v", c, err)
	}
	same, err := ApplyText(old, old)
	if err != nil || same != old {
		t.Fatalf("Apply(rootScalar,rootScalar) not byte-identical")
	}
}

func TestApplyEOFNestedGapCommentIndent(t *testing.T) {
	// Review finding: a trailing comment deeper than the last sibling marker
	// at end of a nested list belongs to the nested container and keeps a
	// sensible indent in the merged output.
	old := "items:\n  - name: a\n    v: 1\n    # EOF-GAP-COMMENT\n"
	new := "items:\n  - name: a\n    v: 1\n"
	merged, err := ApplyText(old, new)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("EOF gap merged:\n%s", merged)
	if !strings.Contains(merged, "    # EOF-GAP-COMMENT") {
		t.Errorf("EOF gap should be emitted at the nested key indent (4 spaces):\n%s", merged)
	}
	if strings.Contains(merged, "\n# EOF-GAP-COMMENT") || strings.HasPrefix(merged, "# EOF-GAP-COMMENT") {
		t.Errorf("EOF gap must not be re-indented to column 0:\n%s", merged)
	}
	c, _, err := DiffText(merged, new)
	if err != nil || len(c) != 0 {
		t.Fatalf("merged vs new = %v err=%v", c, err)
	}
}
