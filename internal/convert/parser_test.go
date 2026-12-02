package convert

import (
	"errors"
	"os"
	"path/filepath"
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
	if !ok || ce.Code != "storage_too_deep" {
		t.Fatalf("expected storage_too_deep CLIError, got %+v", err)
	}
	if strings.Contains(ce.Hint, "--") || strings.Contains(ce.Hint, "atlctl") {
		t.Fatalf("domain package internal/convert must not emit CLI flags in hint, got %q", ce.Hint)
	}

	oversized := strings.Repeat("a", MaxStorageBytes+1)
	if _, err := ParseStorage(oversized); output.ExitCodeOf(err) != output.ExitError {
		t.Fatalf("expected ExitError (1) on oversized storage, got %v", err)
	} else if oce, ok := err.(*output.CLIError); !ok || strings.Contains(oce.Hint, "--") {
		t.Fatalf("oversized storage must not emit CLI flags in hint, got %+v", err)
	}
}

func TestValidateStorageStrictWellFormedness(t *testing.T) {
	invalidCases := []struct {
		name string
		raw  string
	}{
		{"mismatched_closing_tag", `<p><b>x</p>`},
		{"bare_ampersand", `<p>A & B</p>`},
		{"unclosed_p", `<p>unclosed`},
		{"unclosed_macro", `<ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x]]></ac:plain-text-body>`},
		{"unclosed_br", `<p><br></p>`},
		{"unquoted_attr", `<p class=x>y</p>`},
	}
	for _, tc := range invalidCases {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			err := ValidateStorage(tc.raw)
			if err == nil {
				t.Fatalf("expected ValidateStorage to reject %q", tc.raw)
			}
			var ce *output.CLIError
			if !errors.As(err, &ce) || ce.Code != "storage_parse_error" {
				t.Fatalf("expected storage_parse_error for %q, got %#v (%v)", tc.raw, err, err)
			}
		})
	}

	t.Run("multiline_error_reports_line_number", func(t *testing.T) {
		err := ValidateStorage("<p>line 1</p>\n<p>line 2</p>\n<p><b>bad</p>")
		if err == nil || !strings.Contains(err.Error(), "line 3") {
			t.Fatalf("expected error mentioning line 3, got %v", err)
		}
	})

	t.Run("accepts_valid_storage_entities_cdata_and_prefixes", func(t *testing.T) {
		valid := `<p>a&nbsp;b &mdash; &#169;</p><ac:structured-macro ac:name="code"><ac:plain-text-body><![CDATA[x < y]]></ac:plain-text-body></ac:structured-macro><p><ac:link><ri:page ri:content-title="T"/></ac:link><br/></p>`
		if err := ValidateStorage(valid); err != nil {
			t.Fatalf("expected valid storage to pass, got %v", err)
		}
	})

	t.Run("accepts_testdata_convert_xml_fixtures", func(t *testing.T) {
		matches, err := filepath.Glob(filepath.Join("..", "..", "testdata", "convert", "*.xml"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("glob testdata/convert/*.xml: matches=%v err=%v", matches, err)
		}
		for _, p := range matches {
			data, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read %s: %v", p, err)
			}
			if err := ValidateStorage(string(data)); err != nil {
				t.Fatalf("ValidateStorage(%s) failed: %v", p, err)
			}
		}
	})

	t.Run("enforces_depth_and_size_limits", func(t *testing.T) {
		deep := strings.Repeat("<div>", MaxDepth+1) + "x" + strings.Repeat("</div>", MaxDepth+1)
		err := ValidateStorage(deep)
		var ce *output.CLIError
		if !errors.As(err, &ce) || ce.Code != "storage_too_deep" {
			t.Fatalf("expected storage_too_deep, got %#v (%v)", err, err)
		}
		if strings.Contains(ce.Hint, "--") || strings.Contains(ce.Hint, "atlctl") {
			t.Fatalf("ValidateStorage must not emit CLI flags in hint, got %q", ce.Hint)
		}
		oversized := strings.Repeat("a", MaxStorageBytes+1)
		err = ValidateStorage(oversized)
		if !errors.As(err, &ce) || ce.Code != "storage_too_large" {
			t.Fatalf("expected storage_too_large, got %#v (%v)", err, err)
		}
		if strings.Contains(ce.Hint, "--") || strings.Contains(ce.Hint, "atlctl") {
			t.Fatalf("ValidateStorage must not emit CLI flags in hint, got %q", ce.Hint)
		}
	})
}
