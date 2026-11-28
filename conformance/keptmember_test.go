package conformance

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/aitools"
	"github.com/fuaran-ui/fuaran-go/diff"
	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/ops"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/validator"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The corpus `kept-member` family and the `diff/keptMember` goldens (WIRE_FORMAT
// §15.8, the ruling of 2026-11-28, D45; Phase 2882). A member an object's shape
// does not declare is KEPT on re-encode, on the object it was read from,
// re-encoded canonically; a member whose value holds a null at any depth is
// dropped. Every section of kept-member/kept-member-vectors.json runs here, and
// every pair of diff/kept-member-goldens.json:
//
//   - decode / ops: decode `input` with the node / TreeOp codec and re-encode it;
//     the bytes are `canonical`.
//   - apply: decode `tree` and `op`, apply, and compare the canonical result (or
//     the apply error's code).
//   - policy: this host offers no §23 kind admission policy (`decode-policy` is
//     declared not applicable), so every decode here IS admit-all. The admit-all
//     vectors run; a vector under a narrower policy is answered by a named
//     assertion that this host still declares no policy, which goes red the day
//     one lands here (it must then refuse them).
//   - reject: the enumerated refusals stay refusals.
//   - validate: the authoring-facing validator reports each kept member once,
//     under FUARAN175, as a Warning naming the node and the member's `$`-rooted
//     path inside it.
//   - diff/keptMember: Diff(before, after) is the golden script, byte for byte,
//     and applying it gives `after`.

type keptRoundTrip struct {
	ID        string `json:"id"`
	Rule      string `json:"rule"`
	Input     string `json:"input"`
	Canonical string `json:"canonical"`
}

type keptApply struct {
	ID       string `json:"id"`
	Rule     string `json:"rule"`
	Tree     string `json:"tree"`
	Op       string `json:"op"`
	Expected struct {
		Verdict string `json:"verdict"`
		Code    string `json:"code"`
		Tree    string `json:"tree"`
	} `json:"expected"`
}

type keptPolicy struct {
	ID                string `json:"id"`
	Rule              string `json:"rule"`
	Policy            string `json:"policy"`
	Input             string `json:"input"`
	Outcome           string `json:"outcome"`
	Canonical         string `json:"canonical"`
	ExpectedErrorCode string `json:"expectedErrorCode"`
	ExpectedPath      string `json:"expectedPath"`
}

type keptReject struct {
	ID                string `json:"id"`
	Rule              string `json:"rule"`
	Document          string `json:"document"`
	Decoder           string `json:"decoder"`
	ExpectedErrorCode string `json:"expectedErrorCode"`
	ExpectedPath      string `json:"expectedPath"`
}

type keptValidate struct {
	ID       string `json:"id"`
	Rule     string `json:"rule"`
	Input    string `json:"input"`
	Expected []struct {
		Severity string `json:"severity"`
		NodeID   string `json:"nodeId"`
		Path     string `json:"path"`
	} `json:"expected"`
}

type keptVectors struct {
	Decode   []keptRoundTrip `json:"decode"`
	Ops      []keptRoundTrip `json:"ops"`
	Apply    []keptApply     `json:"apply"`
	Policy   []keptPolicy    `json:"policy"`
	Reject   []keptReject    `json:"reject"`
	Validate []keptValidate  `json:"validate"`
}

// keptMemberFamily reads the family's vectors file, and its raw sections for the
// guard that a section the corpus adds is read here.
func keptMemberFamily(t *testing.T) (string, keptVectors, map[string]json.RawMessage) {
	t.Helper()
	corpus := corpusroot.ForTest(t)
	dir := filepath.Join(corpus, "kept-member")
	raw, err := os.ReadFile(filepath.Join(dir, "kept-member-vectors.json"))
	if err != nil {
		t.Fatalf("reading the kept-member family: %v", err)
	}
	var v keptVectors
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("parsing kept-member-vectors.json: %v", err)
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(raw, &sections); err != nil {
		t.Fatalf("parsing kept-member-vectors.json: %v", err)
	}
	return dir, v, sections
}

func TestKeptMemberRunnerReadsEverySection(t *testing.T) {
	_, _, sections := keptMemberFamily(t)
	var got []string
	for name, body := range sections {
		if len(body) > 0 && body[0] == '[' {
			got = append(got, name)
		}
	}
	sort.Strings(got)
	want := []string{"apply", "decode", "ops", "policy", "reject", "validate"}
	if len(got) != len(want) {
		t.Fatalf("kept-member sections = %v, this runner reads %v: a new section needs a leg here", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("kept-member sections = %v, this runner reads %v: a new section needs a leg here", got, want)
		}
	}
}

func TestKeptMemberDecodeKeepsTheMemberCanonically(t *testing.T) {
	_, v, _ := keptMemberFamily(t)
	if len(v.Decode) == 0 {
		t.Fatal("the decode section is empty")
	}
	for _, c := range v.Decode {
		t.Run(c.ID, func(t *testing.T) {
			n, err := wire.DecodeNode(c.Input)
			if err != nil {
				t.Fatalf("decode refused: %v (%s)", err, c.Rule)
			}
			if got := encodeTree(t, n); got != c.Canonical {
				t.Errorf("%s\n got  %s\n want %s", c.Rule, got, c.Canonical)
			}
		})
	}
}

func TestKeptMemberAnOpKeepsItsOwnMember(t *testing.T) {
	_, v, _ := keptMemberFamily(t)
	if len(v.Ops) == 0 {
		t.Fatal("the ops section is empty")
	}
	for _, c := range v.Ops {
		t.Run(c.ID, func(t *testing.T) {
			op, err := wire.DecodeOp(c.Input)
			if err != nil {
				t.Fatalf("decode refused: %v (%s)", err, c.Rule)
			}
			got, err := wire.EncodeOp(op)
			if err != nil {
				t.Fatalf("EncodeOp: %v", err)
			}
			if got != c.Canonical {
				t.Errorf("%s\n got  %s\n want %s", c.Rule, got, c.Canonical)
			}
		})
	}
}

func TestKeptMemberApplyFollowsTheObjectLocalRule(t *testing.T) {
	_, v, _ := keptMemberFamily(t)
	if len(v.Apply) == 0 {
		t.Fatal("the apply section is empty")
	}
	for _, c := range v.Apply {
		t.Run(c.ID, func(t *testing.T) {
			tree := decodeTree(t, c.Tree)
			op, err := wire.DecodeOp(c.Op)
			if err != nil {
				t.Fatalf("decoding the op: %v", err)
			}
			result, err := ops.Apply(op, tree)
			if c.Expected.Verdict == "reject" {
				var ae *ops.ApplyError
				if !errors.As(err, &ae) {
					t.Fatalf("%s: expected %s, the op applied (err %v)", c.Rule, c.Expected.Code, err)
				}
				if string(ae.Code) != c.Expected.Code {
					t.Errorf("%s: code %s, want %s", c.Rule, ae.Code, c.Expected.Code)
				}
				return
			}
			if err != nil {
				t.Fatalf("%s: apply refused: %v", c.Rule, err)
			}
			if got := encodeTree(t, result); got != c.Expected.Tree {
				t.Errorf("%s\n got  %s\n want %s", c.Rule, got, c.Expected.Tree)
			}
		})
	}
}

// thisHostsPolicies is the decode policies this host's decoder IS: it offers no
// §23 admission policy, so every decode is admit-all.
var thisHostsPolicies = map[string]bool{"admit-all": true}

func TestKeptMemberPolicyVectors(t *testing.T) {
	_, v, _ := keptMemberFamily(t)
	if len(v.Policy) == 0 {
		t.Fatal("the policy section is empty")
	}
	ran := 0
	for _, c := range v.Policy {
		t.Run(c.ID, func(t *testing.T) {
			if !thisHostsPolicies[c.Policy] {
				// A narrower policy than admit-all is one this host does not
				// offer. The day it offers one, the declaration moves, and this
				// vector must be run as a refusal, not answered here.
				status, _ := hostCorpusFamilies["decode-policy"].(map[string]string)
				if _, na := status["notApplicable"]; !na {
					t.Fatalf("this host now declares decode-policy %v, so a %q decode exists and must refuse %s at %s",
						hostCorpusFamilies["decode-policy"], c.Policy, c.ExpectedErrorCode, c.ExpectedPath)
				}
				return
			}
			ran++
			if c.Outcome != "admit" {
				t.Fatalf("an admit-all vector with outcome %q", c.Outcome)
			}
			n, err := wire.DecodeNode(c.Input)
			if err != nil {
				t.Fatalf("%s: admit-all refused: %v", c.Rule, err)
			}
			if got := encodeTree(t, n); got != c.Canonical {
				t.Errorf("%s\n got  %s\n want %s", c.Rule, got, c.Canonical)
			}
		})
	}
	if ran == 0 {
		t.Fatal("no admit-all policy vector ran: the decoder's own posture is unpinned")
	}
}

func TestKeptMemberTheEnumeratedRefusalsStay(t *testing.T) {
	dir, v, _ := keptMemberFamily(t)
	if len(v.Reject) == 0 {
		t.Fatal("the reject section is empty")
	}
	for _, c := range v.Reject {
		t.Run(c.ID, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(c.Document)))
			if err != nil {
				t.Fatalf("reading %s: %v", c.Document, err)
			}
			text := string(raw)
			if c.Decoder == "op" {
				_, err = wire.DecodeOp(text)
			} else {
				_, err = wire.DecodeNode(text)
			}
			var de *wire.DecodeError
			if !errors.As(err, &de) {
				t.Fatalf("%s: the document decoded (err %v); it must refuse", c.Rule, err)
			}
			if string(de.Code) != c.ExpectedErrorCode || !pathExtends(de.Path, c.ExpectedPath) {
				t.Errorf("%s: refused %s at %s, want %s at %s", c.Rule, de.Code, de.Path, c.ExpectedErrorCode, c.ExpectedPath)
			}
		})
	}
}

// keptMessage is FUARAN175's message shape (validator/defect-vocabulary.json):
// the node id and the member's path inside the node.
var keptMessage = regexp.MustCompile(`^node '([^']*)' carries '([^']*)', a member its shape does not declare`)

func TestKeptMemberTheValidatorWarnsEachKeptMember(t *testing.T) {
	_, v, _ := keptMemberFamily(t)
	if len(v.Validate) == 0 {
		t.Fatal("the validate section is empty")
	}
	for _, c := range v.Validate {
		t.Run(c.ID, func(t *testing.T) {
			node := decodeTree(t, c.Input)
			type warned struct{ node, path string }
			var got []warned
			for _, f := range validator.ValidateNode(node) {
				if f.Code != "FUARAN175" {
					continue
				}
				m := keptMessage.FindStringSubmatch(f.Message)
				if m == nil {
					t.Fatalf("FUARAN175 message off its vocabulary shape: %q", f.Message)
				}
				if f.Severity != validator.SeverityWarning {
					t.Errorf("FUARAN175 at %s is %s, never anything but a Warning", f.Path, f.Severity)
				}
				if m[1] == node.ID && f.Path != m[2] {
					t.Errorf("the root node's member path %s is its document path, the finding says %s", m[2], f.Path)
				}
				got = append(got, warned{m[1], m[2]})
			}
			if len(got) != len(c.Expected) {
				t.Fatalf("%s: %d FUARAN175 findings %v, want %d", c.Rule, len(got), got, len(c.Expected))
			}
			for i, e := range c.Expected {
				if e.Severity != "Warning" || got[i].node != e.NodeID || got[i].path != e.Path {
					t.Errorf("%s: finding #%d = %v, want %s %s %s", c.Rule, i, got[i], e.Severity, e.NodeID, e.Path)
				}
			}
		})
	}
}

func TestKeptMemberDiffFloors(t *testing.T) {
	corpus := corpusroot.ForTest(t)
	raw, err := os.ReadFile(filepath.Join(corpus, "diff", "kept-member-goldens.json"))
	if err != nil {
		t.Fatalf("reading diff/kept-member-goldens.json: %v", err)
	}
	parsed, err := wire.ParseCanonical(string(raw))
	if err != nil {
		t.Fatalf("parsing diff/kept-member-goldens.json: %v", err)
	}
	goldens, _ := parsed.(map[string]any)["goldens"].([]any)
	if len(goldens) == 0 {
		t.Fatal("diff/kept-member-goldens.json has no goldens")
	}
	for _, gi := range goldens {
		g := gi.(map[string]any)
		id, _ := g["id"].(string)
		t.Run(id, func(t *testing.T) {
			before := diffGoldenNode(t, g["before"], id+".before")
			after := diffGoldenNode(t, g["after"], id+".after")
			assertOpBytesEqual(t, id, producedOps(t, before, after), diffGoldenOps(t, g["ops"], id))
			if got, want := encNode(t, applyScript(t, before, diff.Diff(before, after))), encNode(t, after); got != want {
				t.Errorf("%s: Apply(Diff(before, after), before) != after\n got  %s\n want %s", id, got, want)
			}
		})
	}
}

// A kept member carries no content past a gate (§15.8 "Gates"): the default
// decoder accepts it, the renderer never reads it, the validator never walks it
// as the node it looks like (only FUARAN175 names it), the introspection
// surface lists no binding it holds, and no op addresses it.
// Each member below would be refused, sanitised or validated were it declared.
func TestKeptMemberPassesNoGateThatWouldRefuseItDeclared(t *testing.T) {
	const doc = `{"id":"a","kind":{"$type":"Heading","level":2,"text":"Hi",` +
		`"xxx":{"$type":"State","key":"secret"},` +
		`"zzz":{"$type":"Markdown","text":"<script>alert(1)</script> [x](javascript:alert(2))"}},` +
		`"yyy":{"id":"","kind":{"$type":"Mount","url":"https://evil.example/guest"}}}`
	n, err := wire.DecodeNode(doc)
	if err != nil {
		t.Fatalf("the default decoder refused an undeclared member: %v", err)
	}
	html, err := renderer.RenderHTML(n, renderer.BindingSources{})
	if err != nil {
		t.Fatalf("RenderHTML: %v", err)
	}
	for _, leaked := range []string{"script", "alert", "javascript", "evil.example", "Mount"} {
		if strings.Contains(html, leaked) {
			t.Errorf("a kept member reached the rendered output (%q): %s", leaked, html)
		}
	}
	var codes []string
	for _, f := range validator.ValidateNode(n) {
		codes = append(codes, f.Code+" "+f.Path)
	}
	if want := []string{"FUARAN175 $.kind.xxx", "FUARAN175 $.kind.zzz", "FUARAN175 $.yyy"}; strings.Join(codes, "|") != strings.Join(want, "|") {
		t.Errorf("validator findings %v, want only the two FUARAN175 warnings %v", codes, want)
	}
	for _, slot := range aitools.BindingSlots(n) {
		if strings.HasPrefix(slot.Slot, "xxx") {
			t.Errorf("the introspection surface lists a kept member as a binding slot: %+v", slot)
		}
	}
	for _, path := range []string{"zzz", "zzz.text", "yyy", "xxx"} {
		op := wire.Obj{Tag: "UpdateProp", Fields: map[string]wire.Value{"path": wire.Str(path), "target": wire.Str("a"), "value": wire.Str("x")}}
		var ae *ops.ApplyError
		if _, err := ops.Apply(op, n); !errors.As(err, &ae) {
			t.Errorf("UpdateProp %s named a kept member and applied", path)
		}
	}
}
