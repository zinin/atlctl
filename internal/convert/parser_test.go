package convert

import (
	"strings"
	"testing"

	"github.com/zinin/atlctl/internal/output"
)

func TestParseStorageCDATAEntitiesAndSelfClosingPrefixes(t *testing.T) {
	raw := `<p>Hello&nbsp;&mdash;&nbsp;&laquo;world&raquo;</p>` +
		`<ac:structured-macro ac:name="code"><ac:parameter ac:name="language">go</ac:parameter>` +
		`<ac:plain-text-body><![CDATA[if a > b && c < d { return }]]></ac:plain-text-body></ac:structured-macro>` +
		`<ac:image><ri:attachment ri:filename="a.png"/></ac:image><p>after</p>`

	root, err := ParseStorage(raw)
	if err != nil {
		t.Fatalf("ParseStorage: %v", err)
	}
	if len(root.Children) != 4 {
		t.Fatalf("expected 4 top-level children (p, macro, image, p), got %d", len(root.Children))
	}
	if root.Children[0].Name != "p" || !strings.Contains(root.Children[0].TextContent(), "\u2014") || !strings.Contains(root.Children[0].TextContent(), "\u00ab") {
		t.Fatalf("entities not decoded in first p: %q", root.Children[0].TextContent())
	}
	macro := root.Children[1]
	if macro.Name != "ac:structured-macro" || macro.Attr("ac:name") != "code" {
		t.Fatalf("macro node mismatch: %+v", macro)
	}
	bodyNode := macro.FindChild("ac:plain-text-body")
	if bodyNode == nil || bodyNode.TextContent() != "if a > b && c < d { return }" {
		t.Fatalf("CDATA truncated or missing: %v", bodyNode)
	}
	if root.Children[2].Name != "ac:image" || len(root.Children[2].Children) != 1 || root.Children[2].Children[0].Name != "ri:attachment" {
		t.Fatalf("self-closing ri:attachment swallowed sibling or lost prefix: %+v", root.Children[2])
	}
	if root.Children[3].Name != "p" || root.Children[3].TextContent() != "after" {
		t.Fatalf("sibling after self-closing tag mismatch: %+v", root.Children[3])
	}
}

func TestParseStorageDepthAndSizeLimits(t *testing.T) {
	deep := strings.Repeat("<div>", MaxDepth+1) + "x" + strings.Repeat("</div>", MaxDepth+1)
	_, err := ParseStorage(deep)
	if output.ExitCodeOf(err) != output.ExitError {
		t.Fatalf("expected ExitError (1) on depth > %d, got %v", MaxDepth, err)
	}
	ce, ok := err.(*output.CLIError)
	if !ok || !strings.Contains(ce.Hint, "--format storage") {
		t.Fatalf("expected --format storage hint, got %+v", err)
	}

	oversized := strings.Repeat("a", MaxStorageBytes+1)
	if _, err := ParseStorage(oversized); output.ExitCodeOf(err) != output.ExitError {
		t.Fatalf("expected ExitError (1) on oversized storage, got %v", err)
	}
}
