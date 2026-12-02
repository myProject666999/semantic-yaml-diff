package yamldiff

import (
	"fmt"
	"strings"
)

// KeyRule configures key-based matching for lists whose container path
// matches Pattern. Patterns are dotted map-key paths with indices ignored
// (e.g. "spec.ports"); a '*' segment matches any single segment. A pattern
// without dots also matches the last path segment. The default matching key
// for every list is "name".
type KeyRule struct {
	// Pattern is the dotted path pattern of the list container.
	Pattern string
	// Key is the mapping field whose scalar value identifies entries.
	Key string
}

type config struct {
	keyRules []KeyRule
}

// Option configures Diff and Apply. Both entry points accept the same
// options so matching stays identical.
type Option func(*config)

// WithKeyRules adds list key-matching rules. Rules are evaluated in order;
// the first matching rule wins; otherwise the default key "name" is used.
func WithKeyRules(rules ...KeyRule) Option {
	return func(c *config) {
		c.keyRules = append(c.keyRules, rules...)
	}
}

func newConfig(opts []Option) config {
	c := config{}
	for _, o := range opts {
		o := o
		o(&c)
	}
	return c
}

// Warning describes a non-fatal matching situation (currently the fallback
// from keyed to positional comparison). Warnings never change exit codes.
type Warning struct {
	// Code is a stable machine-readable code, e.g. "key-fallback".
	Code string
	// Path is the container path where the fallback happened.
	Path string
	// Message is a human-readable explanation without source values.
	Message string
	// Line/Column locate the list or offending entry (1-based); zero if
	// unavailable.
	Line   int
	Column int
}

func (w Warning) Error() string {
	if w.Line > 0 {
		return fmt.Sprintf("warning [%s] %s: %s (line %d, column %d)",
			w.Code, w.Path, w.Message, w.Line, w.Column)
	}
	return fmt.Sprintf("warning [%s] %s: %s", w.Code, w.Path, w.Message)
}

// keyFieldFor resolves the matching key field for a list container path.
func (c config) keyFieldFor(p Path) string {
	pathParts := splitPattern(p.PatternPath())
	for _, r := range c.keyRules {
		if r.Key == "" {
			continue
		}
		if patternMatches(r.Pattern, pathParts) {
			return r.Key
		}
	}
	return "name"
}

func splitPattern(p string) []string {
	if p == "" {
		return nil
	}
	return strings.Split(p, ".")
}

// patternMatches reports whether a KeyRule pattern matches the container's
// dotted path parts.
func patternMatches(pattern string, pathParts []string) bool {
	if pattern == "" {
		return false
	}
	pp := strings.Split(pattern, ".")
	if len(pp) == 1 && pp[0] != "*" {
		// Convenience: a bare field-ish pattern matches the last segment.
		if len(pathParts) > 0 && pathParts[len(pathParts)-1] == pp[0] {
			return true
		}
	}
	if len(pp) != len(pathParts) {
		return false
	}
	for i := range pp {
		if pp[i] == "*" {
			continue
		}
		if pp[i] != pathParts[i] {
			return false
		}
	}
	return true
}

// SeqPair is one matched pair of sequence items.
type SeqPair struct {
	Old      *Node
	New      *Node
	OldIndex int
	NewIndex int
	Key      *Value // identity key value (nil in positional mode)
	Field    string
}

// SeqOnly is an item present on only one side.
type SeqOnly struct {
	Node  *Node
	Index int
	Key   *Value
}

// SeqAlignment is the result of aligning two sequences with the shared
// two-layer matching rules.
type SeqAlignment struct {
	Keyed bool
	Field string
	Path  string
	Pairs []SeqPair // matched pairs, ordered by OLD index

	OldOnly []SeqOnly
	NewOnly []SeqOnly

	// MovedOld marks old indices of keyed matched pairs that are not part
	// of the lexicographically-smallest longest retained subsequence.
	MovedOld map[int]bool
}

// alignSeq is THE sequence matching implementation used by both Diff and
// Apply. Eligibility is evaluated per side; if either side fails the
// all-mappings / scalar-key / unique-key rule, the whole pair falls back to
// positional comparison.
func alignSeq(oldS, newS *Node, p Path, cfg config, warns *[]Warning) *SeqAlignment {
	pathStr := p.String()
	field := cfg.keyFieldFor(p)

	oldElig := checkKeyed(oldS, field)
	newElig := checkKeyed(newS, field)

	if !oldElig.ok || !newElig.ok {
		// The warning list is reserved for the ambiguous duplicate-key case
		// (the task's open question): ordinary scalar lists or maps without
		// the configured key use positional comparison silently.
		var warnElig *keyEligibility
		if oldElig.duplicate {
			warnElig = &oldElig
		} else if newElig.duplicate {
			warnElig = &newElig
		}
		if warnElig != nil && warns != nil {
			line, col := oldS.Line, oldS.Column
			if warnElig.pos != nil {
				line, col = warnElig.pos.Line, warnElig.pos.Column
			}
			*warns = append(*warns, Warning{
				Code:    "key-fallback",
				Path:    pathStr,
				Message: fmt.Sprintf("list cannot be matched by key field %q (%s); falling back to index comparison", field, warnElig.reason),
				Line:    line,
				Column:  col,
			})
		}

		al := &SeqAlignment{Keyed: false, Field: field, Path: pathStr, MovedOld: map[int]bool{}}
		n := len(oldS.Items)
		if len(newS.Items) < n {
			n = len(newS.Items)
		}
		for i := 0; i < n; i++ {
			al.Pairs = append(al.Pairs, SeqPair{
				Old: oldS.Items[i], New: newS.Items[i],
				OldIndex: i, NewIndex: i, Field: field,
			})
		}
		for i := n; i < len(oldS.Items); i++ {
			al.OldOnly = append(al.OldOnly, SeqOnly{Node: oldS.Items[i], Index: i})
		}
		for i := n; i < len(newS.Items); i++ {
			al.NewOnly = append(al.NewOnly, SeqOnly{Node: newS.Items[i], Index: i})
		}
		return al
	}

	newIndexByID := map[string]int{}
	for i, it := range newS.Items {
		newIndexByID[keyOfItem(it, field).KeyIdentity()] = i
	}

	al := &SeqAlignment{Keyed: true, Field: field, Path: pathStr, MovedOld: map[int]bool{}}
	matchedNew := map[int]bool{}

	// Pairs in OLD order.
	for oi, it := range oldS.Items {
		k := keyOfItem(it, field)
		ni, ok := newIndexByID[k.KeyIdentity()]
		if !ok {
			al.OldOnly = append(al.OldOnly, SeqOnly{Node: it, Index: oi, Key: k})
			continue
		}
		matchedNew[ni] = true
		al.Pairs = append(al.Pairs, SeqPair{
			Old: it, New: newS.Items[ni], OldIndex: oi, NewIndex: ni, Key: k, Field: field,
		})
	}
	for ni, it := range newS.Items {
		if !matchedNew[ni] {
			al.NewOnly = append(al.NewOnly, SeqOnly{Node: it, Index: ni, Key: keyOfItem(it, field)})
		}
	}
	// Order the matched old indices by NEW position to build the LIS input.
	type ord struct{ oldIdx, newIdx int }
	byNew := make([]ord, 0, len(al.Pairs))
	for _, pr := range al.Pairs {
		byNew = append(byNew, ord{pr.OldIndex, pr.NewIndex})
	}
	// al.Pairs is old-order; sort by new index (new indices are unique).
	for i := 1; i < len(byNew); i++ {
		for j := i; j > 0 && byNew[j-1].newIdx > byNew[j].newIdx; j-- {
			byNew[j-1], byNew[j] = byNew[j], byNew[j-1]
		}
	}
	O := make([]int, len(byNew))
	for i, o := range byNew {
		O[i] = o.oldIdx
	}
	retained := lexSmallestLIS(O)
	retainedSet := map[int]bool{}
	for _, oi := range retained {
		retainedSet[oi] = true
	}
	for _, pr := range al.Pairs {
		if !retainedSet[pr.OldIndex] {
			al.MovedOld[pr.OldIndex] = true
		}
	}
	return al
}

// keyEligibility describes whether one list can use keyed matching.
type keyEligibility struct {
	ok        bool
	reason    string
	pos       *Node // offending node for positioning
	duplicate bool  // true when the only failure is non-unique key values
}

// checkKeyed checks the keyed-matching eligibility of one list: every entry
// must be a mapping, carry the field with a scalar value, and the key values
// must be unique within the list.
func checkKeyed(s *Node, field string) keyEligibility {
	if s == nil {
		return keyEligibility{reason: "missing list"}
	}
	seen := map[string]bool{}
	for _, it := range s.Items {
		if it.Kind != MapNode {
			return keyEligibility{reason: "not every entry is a mapping", pos: it}
		}
		var entry *Entry
		for _, e := range it.Entries {
			if keyPathText(e.Key) == field {
				entry = e
				break
			}
		}
		if entry == nil {
			return keyEligibility{reason: "every entry must carry the key", pos: it}
		}
		if entry.Value == nil || entry.Value.Kind != ScalarNode || entry.Value.V == nil {
			return keyEligibility{reason: "the key value must be a scalar", pos: entry.Value}
		}
		id := entry.Value.V.KeyIdentity()
		if seen[id] {
			return keyEligibility{
				reason:    "key values are not unique within the list",
				pos:       it,
				duplicate: true,
			}
		}
		seen[id] = true
	}
	return keyEligibility{ok: true}
}

func keyOfItem(it *Node, field string) *Value {
	for _, e := range it.Entries {
		if keyPathText(e.Key) == field && e.Value != nil && e.Value.V != nil {
			return e.Value.V
		}
	}
	return &Value{Type: TypeNull}
}

// lexSmallestLIS returns the longest strictly increasing subsequence of O
// (which contains old indices ordered by new position), choosing among all
// maximum-length subsequences the one whose selected old-index sequence is
// lexicographically smallest. Because O values are distinct old indices and
// the selected subsequence is strictly increasing, the returned sequence is
// simultaneously the retained old indices in old-document order.
func lexSmallestLIS(O []int) []int {
	n := len(O)
	if n == 0 {
		return nil
	}
	f := make([]int, n)
	L := 0
	for i := n - 1; i >= 0; i-- {
		f[i] = 1
		for j := i + 1; j < n; j++ {
			if O[j] > O[i] && f[j]+1 > f[i] {
				f[i] = f[j] + 1
			}
		}
		if f[i] > L {
			L = f[i]
		}
	}

	var sel []int
	prevVal := -1
	prevPos := -1
	for rem := L; rem > 0; rem-- {
		bestPos := -1
		bestVal := 0
		for i := prevPos + 1; i < n; i++ {
			if O[i] > prevVal && f[i] == rem {
				if bestPos == -1 || O[i] < bestVal {
					bestPos = i
					bestVal = O[i]
				}
			}
		}
		if bestPos == -1 {
			// Should never happen for a correct DP; keep output stable.
			break
		}
		sel = append(sel, O[bestPos])
		prevVal = O[bestPos]
		prevPos = bestPos
	}
	return sel
}

// MapPair is a matched pair of mapping entries.
type MapPair struct {
	OldEntry *Entry
	NewEntry *Entry
}

// MapAlignment aligns two ordered maps by semantic key equality.
type MapAlignment struct {
	Pairs   []MapPair // matched, in OLD entry order
	OldOnly []*Entry
	NewOnly []*Entry
}

// alignMap is the single map-key matching implementation used by Diff and
// Apply. Map key order never affects equality. When either map repeats a key
// identity (duplicate mapping keys are outside the well-defined keyed case),
// pairs are aligned by occurrence order so that identical documents still
// diff empty and comment transport stays deterministic.
func alignMap(oldM, newM *Node) *MapAlignment {
	if mapHasDuplicateKeys(oldM) || mapHasDuplicateKeys(newM) {
		al := &MapAlignment{}
		n := len(oldM.Entries)
		if len(newM.Entries) < n {
			n = len(newM.Entries)
		}
		for i := 0; i < n; i++ {
			al.Pairs = append(al.Pairs, MapPair{OldEntry: oldM.Entries[i], NewEntry: newM.Entries[i]})
		}
		for i := n; i < len(oldM.Entries); i++ {
			al.OldOnly = append(al.OldOnly, oldM.Entries[i])
		}
		for i := n; i < len(newM.Entries); i++ {
			al.NewOnly = append(al.NewOnly, newM.Entries[i])
		}
		return al
	}

	newByID := map[string]*Entry{}
	for _, e := range newM.Entries {
		if e.Key != nil && e.Key.V != nil {
			newByID[e.Key.V.KeyIdentity()] = e
		}
	}
	used := map[*Entry]bool{}
	al := &MapAlignment{}
	for _, oe := range oldM.Entries {
		if oe.Key == nil || oe.Key.V == nil {
			al.OldOnly = append(al.OldOnly, oe)
			continue
		}
		id := oe.Key.V.KeyIdentity()
		if ne, ok := newByID[id]; ok && !used[ne] {
			used[ne] = true
			al.Pairs = append(al.Pairs, MapPair{OldEntry: oe, NewEntry: ne})
		} else {
			al.OldOnly = append(al.OldOnly, oe)
		}
	}
	for _, ne := range newM.Entries {
		if !used[ne] {
			al.NewOnly = append(al.NewOnly, ne)
		}
	}
	return al
}

func mapHasDuplicateKeys(m *Node) bool {
	seen := map[string]bool{}
	for _, e := range m.Entries {
		if e.Key == nil || e.Key.V == nil {
			continue
		}
		id := e.Key.V.KeyIdentity()
		if seen[id] {
			return true
		}
		seen[id] = true
	}
	return false
}

// matchValueText renders a list identity key for a path segment.
func matchValueText(k *Value) string {
	if k == nil {
		return ""
	}
	if k.Type == TypeString {
		return k.Str
	}
	return k.Display()
}
