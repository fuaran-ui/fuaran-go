package renderer

import (
	"math"
	"sort"
	"strings"

	"github.com/fuaran-ui/fuaran-go/wire"
	"github.com/fuaran-ui/fuaran-go/wire/idl"
)

// The `Binding.State` SEEDING pass — `WIRE_FORMAT.md` §24.4.
//
// §24.1 says what a declared default resolves to FOR THE READER THAT CARRIES
// IT. §24.4 says what it means for every OTHER reader of the same slot: a
// `Binding.State` carrying a `defaultValue` DECLARES the value of its slot, so
// a grid bound to `$state.members` and carrying the rows, beside a badge whose
// `Transform` derives over the same key and carries nothing, read the same
// rows.
//
// It is a RENDER-parity obligation, not a codec one (§24.6): the bytes
// round-trip identically with or without the rule, which is exactly why no
// codec family catches a host that has not adopted it. `render(tree, data) →
// bytes` stays a pure function — a seed is authored data that travels in the
// document, so resolving it costs this host no session state and does not move
// the library-not-a-runtime line, on the same reasoning that admitted the
// declared-default resolution in `resolveBinding`.
//
// The five rules, ported from the SPECIFICATION rather than from either
// reference implementation, and each answering a question two readers of one
// key raise that one does not:
//
//  1. WHO DECLARES — any `Binding.State` with a present `defaultValue`, in any
//     slot. There is no separate declaration form and no new namespace.
//  2. PRECEDENCE — host value > written value > seed. A seed is the value of a
//     slot before anything else has said anything, never an override; this host
//     holds no written values, so it lays the seeds UNDER the caller's own
//     `BindingSources` and the caller wins every key it names.
//  3. ORDER-INDEPENDENCE — seeding happens over the WHOLE tree before any
//     binding resolves, so a badge that appears before the grid declaring the
//     rows is not a special case and document order carries no meaning.
//  4. TWO DECLARATIONS OF ONE KEY — a disagreement is `FUARAN106` (a validator
//     concern, not this one), but a renderer must still be deterministic and
//     takes the FIRST declaration in tree order. An EMPTY declaration declares
//     nothing: it is the value an unseeded slot already has.
//  5. A HOST-RESERVED KEY IS NEVER SEEDED — a seed is a tree-originated write,
//     and §12's reserved `host.` namespace refuses those on every path.
//
// THE WALK IS TYPED BY THE GENERATED FIELD ROWS (Phase 2945), and a declaration
// is a `State` standing where a row puts a binding. The walk carries each value's
// declared type down from the `wire/idl` rows (kinds, records, union cases, the
// node envelope), so it holds no hand-kept list of slots for a new binding-bearing
// field to miss. Two rules follow from the types.
//
// Rule 1 counts a default only where the slot can READ it: a `State` default the
// slot's parser cannot read — a number or an object where a string is typed, a
// string where a boolean is — declares nothing (WIRE_FORMAT §5, *An unreadable
// `defaultValue` is a VALUE*, rule 2; §24.9). At a `Binding<str|bool|int|float>`
// the default is read as that scalar.
//
// A LITERAL VALUE holds no declaration (Phase 3290). At a position the rows type
// as `json` — a custom node's prop, the value an `Action.SetState` writes, what a
// `Static` or a default carries at a `Binding<json>` — an object spelled like a
// `State` is data, and so is a member no row declares, which is carried and not
// read. The walk enters neither.

// HostReservedStatePrefix names the HOST-OWNED state namespace (§12): a
// tree-originated write naming one of these keys is refused, so a
// tree-originated SEED naming one must be too.
const HostReservedStatePrefix = "host."

// CollectStateSeeds returns the value each `$state.<key>` slot carries before
// anything else has said anything — rule 1 filtered by rules 4 and 5.
//
// Nil when the tree declares nothing, so an unseeded tree costs one walk and no
// allocation.
func CollectStateSeeds(node wire.Node) map[string]wire.Value {
	var seeds map[string]wire.Value
	seedWalkNode(node, &seeds)
	return seeds
}

// WithStateSeeds lays a tree's seeds UNDER a caller's own binding sources
// (rule 2: the caller wins every key it names). The caller's map is never
// mutated — a host may reuse one across renders — and is returned unchanged
// when the tree declares nothing.
func WithStateSeeds(node wire.Node, sources BindingSources) BindingSources {
	seeds := CollectStateSeeds(node)
	if len(seeds) == 0 {
		return sources
	}
	// Phase 1663 — the identity-keyed map is Values on the widened record, and
	// MergedWith carries the host instant and the ambient locale along with it.
	// A caller merging maps by hand would silently drop both.
	merged := make(map[string]wire.Value, len(seeds)+len(sources.Values))
	for k, v := range seeds {
		merged[k] = v
	}
	for k, v := range sources.Values {
		merged[k] = v
	}
	out := sources
	out.Values = merged
	return out
}

// unionCaseKey indexes pre-sorted walkable field rows for one union case.
type unionCaseKey struct {
	union string
	tag   string
}

var (
	kindSeedFields         map[string][]idl.Field
	recordSeedFields       map[string][]idl.Field
	unionCaseSeedFields    map[unionCaseKey][]idl.Field
	nodeEnvelopeSeedFields []idl.Field
)

func init() {
	kindSeedFields = make(map[string][]idl.Field, len(idl.Kinds))
	for _, k := range idl.Kinds {
		if rows := preSortedSeedFields(k.Fields); len(rows) > 0 {
			kindSeedFields[k.Tag] = rows
		}
	}
	recordSeedFields = make(map[string][]idl.Field, len(idl.Records))
	for _, r := range idl.Records {
		if rows := preSortedSeedFields(r.Fields); len(rows) > 0 {
			recordSeedFields[r.Name] = rows
		}
	}
	unionCaseSeedFields = make(map[unionCaseKey][]idl.Field, len(idl.Unions)*4)
	for _, u := range idl.Unions {
		for _, c := range u.Cases {
			if rows := preSortedSeedFields(c.Fields); len(rows) > 0 {
				unionCaseSeedFields[unionCaseKey{u.Name, c.Tag}] = rows
			}
		}
	}
	nodeEnvelopeSeedFields = preSortedSeedFields(idl.NodeFields)
}

// canCarrySeed reports whether an IDL type can reach a Node or a Binding.
// Pure scalar, enum, closure and untyped json fields never carry declarations,
// so dropping them once at init avoids probing them on every object.
func canCarrySeed(t idl.Type) bool {
	switch t.Kind {
	case idl.TNode, idl.TVar, idl.TRecord, idl.TUnion:
		return true
	case idl.THosted:
		return t.Elem == nil || canCarrySeed(*t.Elem)
	case idl.TList, idl.TMap:
		return t.Elem != nil && canCarrySeed(*t.Elem)
	}
	return false
}

func preSortedSeedFields(fields []idl.Field) []idl.Field {
	var rows []idl.Field
	for _, f := range fields {
		if canCarrySeed(f.Type) {
			rows = append(rows, f)
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].Name < rows[j].Name
	})
	return rows
}

// seedWalkNode types a node by its kind's pre-sorted walkable rows and its envelope's.
func seedWalkNode(n wire.Node, seeds *map[string]wire.Value) {
	seedWalkFields(n.Kind.Fields, kindSeedFields[n.Kind.Tag], nil, seeds)
	seedWalkFields(n.Extras, nodeEnvelopeSeedFields, nil, seeds)
}

// seedWalkFields walks an object's members, each at the type its row declares
// (with a union's type variable bound to arg). A member no row declares is
// carried, not read, so it is not walked.
//
// Object members are visited in SORTED KEY ORDER, which is the canonical
// document's own member order (the encoder emits the same ordinal sort), so
// "first in tree order" is a property of the BYTES rather than of this host's
// map iteration — Go randomises the latter, and a rule that decided which of
// two conflicting declarations wins by hash seed would be deterministic in
// name only. Array order is the wire's own and is honoured as it stands.
//
// rows is pre-filtered to seed-capable fields and pre-sorted by Name at init,
// so probing fields[row.Name] in row order visits the exact same intersection
// in the exact same ordinal order with zero per-object slice allocations or sorts.
func seedWalkFields(fields map[string]wire.Value, rows []idl.Field, arg *idl.Type, seeds *map[string]wire.Value) {
	if len(fields) == 0 || len(rows) == 0 {
		return
	}
	for i := range rows {
		row := &rows[i]
		if val, ok := fields[row.Name]; ok {
			seedWalkTyped(val, bindVar(row.Type, arg), seeds)
		}
	}
}

// jsonType is a value the rows do not type, and bindingOfJSON the binding over one.
var (
	jsonType      = idl.Type{Kind: idl.TJSON}
	bindingOfJSON = idl.Type{Kind: idl.TUnion, Name: "Binding", Args: []idl.Type{jsonType}}
)

// seedWalkTyped descends one value at the type t its position declares. A literal
// value, and a value whose shape is not the one t describes, holds no declaration.
func seedWalkTyped(v wire.Value, t idl.Type, seeds *map[string]wire.Value) {
	if t.Kind == idl.TJSON {
		return
	}
	if n, ok := v.(wire.Node); ok {
		seedWalkNode(n, seeds)
		return
	}
	switch t.Kind {
	case idl.THosted:
		// A host-surface member is read as its wire type; one the rows state only as
		// json (a Transform's source, a Range's value, an I18n argument) is a binding
		// where it is spelled as one, over a value the rows do not type.
		if t.Elem != nil {
			seedWalkTyped(v, *t.Elem, seeds)
		} else {
			seedWalkTyped(v, bindingOfJSON, seeds)
		}
	case idl.TList:
		if arr, ok := v.(wire.Arr); ok && t.Elem != nil {
			for _, item := range arr {
				seedWalkTyped(item, *t.Elem, seeds)
			}
		}
	case idl.TMap:
		if obj, ok := v.(wire.Obj); ok && t.Elem != nil {
			for _, name := range sortedNames(obj.Fields) {
				seedWalkTyped(obj.Fields[name], *t.Elem, seeds)
			}
		}
	case idl.TRecord:
		if obj, ok := v.(wire.Obj); ok {
			seedWalkFields(obj.Fields, recordSeedFields[t.Name], nil, seeds)
		}
	case idl.TUnion:
		obj, ok := v.(wire.Obj)
		if !ok {
			return
		}
		var arg *idl.Type
		if len(t.Args) == 1 {
			arg = &t.Args[0]
			if arg.Kind == idl.THosted && arg.Elem == nil {
				arg = &jsonType // what a binding over a host's value carries is data.
			}
		}
		if arg != nil && obj.Tag == "State" && t.Name == "Binding" {
			seedWalkState(obj, *arg, seeds)
			return
		}
		seedWalkFields(obj.Fields, unionCaseSeedFields[unionCaseKey{t.Name, obj.Tag}], arg, seeds)
	}
}

// seedWalkState records a `State` at a typed position: its default seeds only
// where the slot can read it. An unreadable default declares nothing and is not
// walked into — it resolves to nothing, so nothing inside it is a declaration.
func seedWalkState(obj wire.Obj, arg idl.Type, seeds *map[string]wire.Value) {
	declared, present := obj.Fields["defaultValue"]
	if !present {
		return
	}
	if read, ok := readSeed(arg, declared); ok {
		recordSeed(obj, read, seeds)
		seedWalkTyped(read, arg, seeds)
	}
}

// readSeed reads a declared default at a typed slot: the scalar slots by
// readDefault, and the options slot (a `Binding<SelectOption list>`) by the
// decoder's own reader when the default is a `Static` envelope (§24.9, Phase
// 2960). The decoder carries such a default as written, because its parser reads
// a bare list there; the envelope seeds the list it wraps, in the typed form the
// same list written bare decodes to, and nothing when the wrapped value is not an
// option list. The envelope object itself is never a seed.
func readSeed(slot idl.Type, v wire.Value) (wire.Value, bool) {
	if isSelectOptionList(slot) {
		if obj, ok := v.(wire.Obj); ok && obj.Tag == "Static" {
			inner, has := obj.Fields["value"]
			if !has {
				return nil, false
			}
			read, err := wire.DecodeSelectOptions(inner)
			return read, err == nil
		}
	}
	return readDefault(slot.Kind, v)
}

func isSelectOptionList(t idl.Type) bool {
	return t.Kind == idl.TList && t.Elem != nil && t.Elem.Kind == idl.TRecord && t.Elem.Name == "SelectOption"
}

// readDefault reads a declared default as the scalar a slot types it, by the
// reference host's readers (`requireString` / `requireBool` / `requireFloat` /
// `requireInt`): a JSON string; a JSON boolean; any JSON number or one of §7's
// three sentinel strings; a finite integral number inside the signed 32-bit
// range. Each first unwraps a `Static` envelope (§3.6). A slot that is not a
// scalar reads its default as carried.
func readDefault(slot idl.TypeKind, v wire.Value) (wire.Value, bool) {
	switch slot {
	case idl.TStr, idl.TBool, idl.TFloat, idl.TInt:
	default:
		return v, true
	}
	if obj, ok := v.(wire.Obj); ok && obj.Tag == "Static" {
		if inner, has := obj.Fields["value"]; has {
			v = inner
		}
	}
	switch slot {
	case idl.TStr:
		_, ok := v.(wire.Str)
		return v, ok
	case idl.TBool:
		_, ok := v.(wire.Bool)
		return v, ok
	case idl.TFloat:
		switch t := v.(type) {
		case wire.Int, wire.Float:
			return v, true
		case wire.Str:
			return v, t == "NaN" || t == "Infinity" || t == "-Infinity"
		}
		return v, false
	default: // idl.TInt
		var f float64
		switch t := v.(type) {
		case wire.Int:
			f = float64(t)
		case wire.Float:
			f = float64(t)
		default:
			return v, false
		}
		return v, !math.IsInf(f, 0) && !math.IsNaN(f) && f == math.Floor(f) && f >= math.MinInt32 && f <= math.MaxInt32
	}
}

func hasTypeVar(t idl.Type) bool {
	if t.Kind == idl.TVar {
		return true
	}
	for _, a := range t.Args {
		if hasTypeVar(a) {
			return true
		}
	}
	return t.Elem != nil && hasTypeVar(*t.Elem)
}

// bindVar replaces a union's type variable in t with arg.
func bindVar(t idl.Type, arg *idl.Type) idl.Type {
	if arg == nil || !hasTypeVar(t) {
		return t
	}
	if t.Kind == idl.TVar {
		return *arg
	}
	if len(t.Args) > 0 {
		args := make([]idl.Type, len(t.Args))
		for i, a := range t.Args {
			args[i] = bindVar(a, arg)
		}
		t.Args = args
	}
	if t.Elem != nil {
		elem := bindVar(*t.Elem, arg)
		t.Elem = &elem
	}
	return t
}

func sortedNames(fields map[string]wire.Value) []string {
	names := make([]string, 0, len(fields))
	for name := range fields {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// recordSeed applies rules 1, 4 and 5 to one `Binding.State` object whose
// default, as its slot reads it, is declared.
func recordSeed(obj wire.Obj, declared wire.Value, seeds *map[string]wire.Value) {
	key, ok := obj.Fields["key"].(wire.Str)
	if !ok || declared == nil {
		return // rule 1 — a reader that declares nothing seeds nothing.
	}
	if strings.HasPrefix(string(key), HostReservedStatePrefix) {
		return // rule 5.
	}
	if isEmptyStateDeclaration(declared) {
		return // rule 4 — an empty declaration declares nothing.
	}
	if *seeds == nil {
		*seeds = make(map[string]wire.Value, 4)
	}
	if _, taken := (*seeds)[string(key)]; taken {
		return // rule 4 — the FIRST declaration in tree order wins.
	}
	(*seeds)[string(key)] = declared
}

// isEmptyStateDeclaration reports the EMPTY table, which is what a seed must
// not be.
//
// `"defaultValue": []` is the identity of the seeding lattice, not a claim
// about content: an unseeded slot already resolves to the empty table, so an
// empty declaration adds nothing an absent one does not already say. Both
// consequences are load-bearing rather than tidy. It must not WIN the
// first-declaration race — `{"$type":"State","key":"members","defaultValue":[]}`
// is how a `Transform` source slot says "I read this key and carry no data of
// my own", so a badge spelling it before the grid that carries the rows would
// otherwise seed the slot EMPTY and make §24.4's rule 3 false. And it must not
// CONFLICT, or that same pair would raise `FUARAN106` against the grid beside
// it — an Error on the very document the seeding rule exists to make work.
func isEmptyStateDeclaration(v wire.Value) bool {
	switch t := v.(type) {
	case wire.Arr:
		return len(t) == 0
	case wire.Obj:
		// The canonical columnar spelling of the same nothing.
		if cols, ok := t.Fields["columns"].(wire.Obj); ok {
			return len(cols.Fields) == 0
		}
	}
	return false
}
