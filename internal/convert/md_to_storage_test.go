package convert

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeCodeLanguage(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"python", "python", true},
		{"py", "python", true},
		{"js", "javascript", true},
		{"sh", "bash", true},
		{"shell", "bash", true},
		{"yml", "yaml", true},
		{"ps1", "powershell", true},
		{"Go", "go", true},
		{"c++", "cpp", true},
		{"none", "none", true},
		{"unknownlang", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := NormalizeCodeLanguage(tc.in)
		if got != tc.want || ok != tc.ok {
			t.Errorf("NormalizeCodeLanguage(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

func TestMarkdownToStorageGoldenTable(t *testing.T) {
	opts := MarkdownToStorageOptions{
		BaseURL: "https://wiki.example.com",
		PageID:  "123456",
	}
	cases := []string{
		"md2storage_basic",
		"md2storage_gfm",
		"md2storage_links_images",
	}
	for _, name := range cases {
		t.Run(name, func(t *testing.T) {
			mdBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "convert", name+".md"))
			if err != nil {
				t.Fatalf("read md: %v", err)
			}
			wantBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "convert", name+".xml"))
			if err != nil {
				t.Fatalf("read xml: %v", err)
			}
			got, err := MarkdownToStorage(string(mdBytes), opts)
			if err != nil {
				t.Fatalf("MarkdownToStorage: %v", err)
			}
			want := strings.TrimSpace(string(wantBytes))
			if got != want {
				t.Fatalf("mismatch for %s:\ngot:\n%s\nwant:\n%s", name, got, want)
			}
			// Every generated XHTML storage fragment must parse cleanly via ParseStorage.
			if _, err := ParseStorage(got); err != nil {
				t.Fatalf("ParseStorage failed on generated XHTML for %s: %v\n%s", name, err, got)
			}
		})
	}

	// Verify all 6 callout types work case-insensitively.
	for _, kind := range []string{"info", "note", "warning", "tip", "panel", "expand"} {
		md := "> [!" + strings.ToUpper(kind) + "] Title\n> Body"
		got, err := MarkdownToStorage(md, opts)
		if err != nil {
			t.Fatalf("callout %s: %v", kind, err)
		}
		if !strings.Contains(got, `ac:name="`+kind+`"`) || !strings.Contains(got, `<ac:parameter ac:name="title">Title</ac:parameter>`) {
			t.Fatalf("callout %s unexpected output: %s", kind, got)
		}
	}
}

func TestMarkdownToStorageSplitsCDATASentinel(t *testing.T) {
	md := "```xml\n<tag><![CDATA[inner]]></tag>\n```\n"
	got, err := MarkdownToStorage(md, MarkdownToStorageOptions{})
	if err != nil {
		t.Fatalf("MarkdownToStorage: %v", err)
	}
	if !strings.Contains(got, "]]]]><![CDATA[>") {
		t.Fatalf("expected split CDATA sentinel in output:\n%s", got)
	}
	root, err := ParseStorage(got)
	if err != nil {
		t.Fatalf("ParseStorage failed on split CDATA: %v\n%s", err, got)
	}
	if !strings.Contains(root.TextContent(), "<![CDATA[inner]]>") {
		t.Fatalf("decoded CDATA text lost sentinel, got %q", root.TextContent())
	}
}

func FuzzMarkdownToStorage(f *testing.F) {
	seeds := []string{
		"# Hello\n\n**bold** `code`",
		"```go\nif a > b && c < d { _ = \"]]>\" }\n```",
		"> [!info] Title\n> line 1\n>\n> - [x] task\n",
		"| a | b |\n| - | - |\n| 1<br>2 | <script>x</script> |\n",
		"![alt](pic.png) [@u](user:u) [p](https://wiki.example.com/display/S/T)",
		"\x00\x07\x0b<div>raw</div>]]>",
	}
	for _, s := range seeds {
		f.Add(s)
	}
	opts := MarkdownToStorageOptions{BaseURL: "https://wiki.example.com", PageID: "42"}
	f.Fuzz(func(t *testing.T, md string) {
		if len(md) > 64*1024 {
			return
		}
		out, err := MarkdownToStorage(md, opts)
		if err != nil {
			return
		}
		if _, perr := ParseStorage(out); perr != nil {
			t.Fatalf("ParseStorage failed on MarkdownToStorage output: %v\nmd=%q\nout=%q", perr, md, out)
		}
	})
}
