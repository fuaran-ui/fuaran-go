package conformance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fuaran-ui/fuaran-go/internal/corpusroot"
	"github.com/fuaran-ui/fuaran-go/renderer"
	"github.com/fuaran-ui/fuaran-go/wire"
)

// The custom-placeholder leg (WIRE_FORMAT.md 25.7, Phase 2917): the
// identity-only placeholder a server emits for a Custom node with no registered
// renderer, pinned by the corpus. Each vector's node is decoded and rendered;
// the wrapper carrying its address must open its class with kindClass and hold
// placeholder as its first child, byte for byte.

type customPlaceholderVector struct {
	ID          string `json:"id"`
	Node        string `json:"node"`
	KindClass   string `json:"kindClass"`
	Placeholder string `json:"placeholder"`
}

// splitAtWrapper returns the class value of the element carrying the node's
// address, and the markup after that element's open tag.
func splitAtWrapper(t *testing.T, html, nodeID string) (string, string) {
	t.Helper()
	at := strings.Index(html, `data-fuaran-node-id="`+nodeID+`"`)
	if at < 0 {
		t.Fatalf("no wrapper carrying the address %s in: %s", nodeID, html)
	}
	start := strings.LastIndex(html[:at], "<")
	end := start + strings.Index(html[start:], ">")
	tag := html[start : end+1]
	from := strings.Index(tag, `class="`)
	if from < 0 {
		t.Fatalf("the wrapper of %s carries no class: %s", nodeID, tag)
	}
	from += len(`class="`)
	return tag[from : from+strings.Index(tag[from:], `"`)], html[end+1:]
}

func TestCustomPlaceholderCorpus(t *testing.T) {
	corpus := corpusroot.ForTest(t)
	raw, err := os.ReadFile(filepath.Join(corpus, "custom-placeholder", "custom-placeholder-vectors.json"))
	if err != nil {
		t.Fatalf("reading the custom-placeholder family: %v", err)
	}
	var file struct {
		Vectors []customPlaceholderVector `json:"vectors"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatalf("parsing the custom-placeholder family: %v", err)
	}
	if len(file.Vectors) == 0 {
		t.Fatal("the custom-placeholder family holds no vectors")
	}
	for _, v := range file.Vectors {
		t.Run(v.ID, func(t *testing.T) {
			node, err := wire.DecodeNode(v.Node)
			if err != nil {
				t.Fatalf("decoding the node: %v", err)
			}
			html, err := renderer.RenderHTML(node, renderer.BindingSources{})
			if err != nil {
				t.Fatalf("rendering the node: %v", err)
			}
			class, inside := splitAtWrapper(t, html, node.ID)
			if class != v.KindClass && !strings.HasPrefix(class, v.KindClass+" ") {
				t.Errorf("the wrapper class %q does not start with %q", class, v.KindClass)
			}
			if !strings.HasPrefix(inside, v.Placeholder) {
				t.Errorf("the wrapper's first child is not the placeholder\n got: %s\nwant: %s", inside, v.Placeholder)
			}
		})
	}
}
