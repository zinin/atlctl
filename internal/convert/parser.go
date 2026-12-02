// Package convert handles Confluence DC storage XHTML parsing, conversion to/from
// Markdown, canonicalization, and lossless round-trip verification (§12).
package convert

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/net/html"

	"github.com/zinin/atlctl/internal/output"
)

const (
	// MaxDepth limits XHTML element nesting to guard against degenerate inputs (§12.1).
	MaxDepth = 200
	// MaxStorageBytes limits storage body size to 20 MiB (§12.1).
	MaxStorageBytes = 20 * 1024 * 1024
)

// NodeKind distinguishes element and text nodes in the storage AST.
type NodeKind int

const (
	ElementNode NodeKind = iota
	TextNode
)

// Attr is a single XML attribute preserving its namespace prefix and order.
type Attr struct {
	Name  string
	Value string
}

// Node is a lightweight XHTML storage AST node preserving ac:/ri: prefixes and CDATA markers.
type Node struct {
	Kind     NodeKind
	Name     string
	Attrs    []Attr
	Text     string
	IsCDATA  bool
	Children []*Node
}

// Attr returns the first attribute value matching name (case-sensitive, falling back to case-insensitive).
func (n *Node) Attr(name string) string {
	for _, a := range n.Attrs {
		if a.Name == name {
			return a.Value
		}
	}
	for _, a := range n.Attrs {
		if strings.EqualFold(a.Name, name) {
			return a.Value
		}
	}
	return ""
}

// FindChild returns the first direct child element with the given name.
func (n *Node) FindChild(name string) *Node {
	for _, c := range n.Children {
		if c.Kind == ElementNode && strings.EqualFold(c.Name, name) {
			return c
		}
	}
	return nil
}

// TextContent returns the concatenated text of n and all descendants.
func (n *Node) TextContent() string {
	var b strings.Builder
	var walk func(*Node)
	walk = func(cur *Node) {
		if cur.Kind == TextNode {
			b.WriteString(cur.Text)
			return
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(n)
	return b.String()
}

const syntheticRootTag = "atlctl-root"

func qualifiedName(n xml.Name) string {
	if n.Space == "" {
		return n.Local
	}
	switch n.Space {
	case "http://atlassian.com/content":
		return "ac:" + n.Local
	case "http://atlassian.com/resource/identifier":
		return "ri:" + n.Local
	case "http://www.w3.org/1999/xhtml":
		return n.Local
	default:
		return n.Space + ":" + n.Local
	}
}

// storageAutoClose lists HTML void elements safe to auto-close in Confluence storage XHTML.
// Crucially, "link" and "param" are omitted because encoding/xml matches AutoClose on Local
// name only and would otherwise prematurely close <ac:link> containers.
var storageAutoClose = []string{
	"area", "base", "br", "col", "embed", "hr", "img", "input", "meta", "source", "track", "wbr",
}

// ParseStorage parses a Confluence XHTML storage fragment using encoding/xml in lenient mode (§12.1).
// Returns a synthetic root ElementNode whose Children are the top-level nodes of raw.
func ParseStorage(raw string) (*Node, error) {
	if len(raw) > MaxStorageBytes {
		return nil, output.NewError(
			output.ExitError,
			"storage_too_large",
			fmt.Sprintf("cannot parse page storage: body size %d exceeds %d byte limit", len(raw), MaxStorageBytes),
			"use --format storage to inspect raw XHTML",
		)
	}
	root := &Node{Kind: ElementNode, Name: syntheticRootTag}
	if strings.TrimSpace(raw) == "" {
		return root, nil
	}

	wrapped := "<" + syntheticRootTag + ">" + raw + "</" + syntheticRootTag + ">"
	dec := xml.NewDecoder(strings.NewReader(wrapped))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.AutoClose = storageAutoClose

	stack := []*Node{root}
	seenSyntheticRoot := false
	var prevOffset int64

	for {
		tok, err := dec.Token()
		curOffset := dec.InputOffset()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			line := 1
			var se *xml.SyntaxError
			if errors.As(err, &se) && se.Line > 0 {
				line = se.Line
			}
			return nil, output.WrapError(
				output.ExitError,
				"storage_parse_error",
				fmt.Sprintf("cannot parse page storage (line %d): %v", line, err),
				"use --format storage to inspect raw XHTML",
				err,
			)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			name := qualifiedName(t.Name)
			if !seenSyntheticRoot && name == syntheticRootTag {
				seenSyntheticRoot = true
				prevOffset = curOffset
				continue
			}
			if len(stack) > MaxDepth {
				return nil, output.NewError(
					output.ExitError,
					"storage_too_deep",
					fmt.Sprintf("cannot parse page storage: element nesting exceeds limit of %d", MaxDepth),
					"use --format storage to inspect raw XHTML",
				)
			}
			attrs := make([]Attr, 0, len(t.Attr))
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" || a.Name.Local == "xmlns" {
					continue
				}
				attrs = append(attrs, Attr{Name: qualifiedName(a.Name), Value: a.Value})
			}
			elem := &Node{
				Kind:  ElementNode,
				Name:  name,
				Attrs: attrs,
			}
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, elem)
			stack = append(stack, elem)

		case xml.EndElement:
			name := qualifiedName(t.Name)
			if name == syntheticRootTag && len(stack) == 1 {
				prevOffset = curOffset
				continue
			}
			for i := len(stack) - 1; i >= 1; i-- {
				if strings.EqualFold(stack[i].Name, name) {
					stack = stack[:i]
					break
				}
			}

		case xml.CharData:
			if len(t) == 0 {
				prevOffset = curOffset
				continue
			}
			isCDATA := false
			if prevOffset >= 0 && int(prevOffset) < len(wrapped) && int(curOffset) <= len(wrapped) && curOffset > prevOffset {
				seg := wrapped[prevOffset:curOffset]
				if strings.Contains(seg, "<![CDATA[") {
					isCDATA = true
				}
			}
			parent := stack[len(stack)-1]
			parent.Children = append(parent.Children, &Node{
				Kind:    TextNode,
				Text:    string(t),
				IsCDATA: isCDATA,
			})
		}
		prevOffset = curOffset
	}

	return root, nil
}

// ValidateStorage strictly checks Confluence storage XHTML well-formedness before
// uploading user-supplied or generated storage bodies (strict XML with HTML named
// entities and no auto-close, while allowing undeclared ac:/ri: namespace prefixes).
func ValidateStorage(raw string) error {
	if len(raw) > MaxStorageBytes {
		return output.NewError(
			output.ExitError,
			"storage_too_large",
			fmt.Sprintf("cannot parse page storage: body size %d exceeds %d byte limit", len(raw), MaxStorageBytes),
			"use --format storage to inspect raw XHTML",
		)
	}
	if strings.TrimSpace(raw) == "" {
		return nil
	}

	wrapped := "<" + syntheticRootTag + ">" + raw + "</" + syntheticRootTag + ">"
	dec := xml.NewDecoder(strings.NewReader(wrapped))
	dec.Strict = true
	dec.Entity = xml.HTMLEntity

	seenSyntheticRoot := false
	depth := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			line := 1
			var se *xml.SyntaxError
			if errors.As(err, &se) && se.Line > 0 {
				line = se.Line
			}
			return output.WrapError(
				output.ExitError,
				"storage_parse_error",
				fmt.Sprintf("cannot parse page storage (line %d): %v", line, err),
				"fix the XHTML syntax error before uploading",
				err,
			)
		}

		switch t := tok.(type) {
		case xml.StartElement:
			if !seenSyntheticRoot && qualifiedName(t.Name) == syntheticRootTag {
				seenSyntheticRoot = true
				continue
			}
			depth++
			if depth > MaxDepth {
				return output.NewError(
					output.ExitError,
					"storage_too_deep",
					fmt.Sprintf("cannot parse page storage: element nesting exceeds limit of %d", MaxDepth),
					"use --format storage to inspect raw XHTML",
				)
			}
		case xml.EndElement:
			if depth > 0 {
				depth--
			}
		}
	}
	return nil
}

// ToHTMLNode converts our storage AST into a golang.org/x/net/html document tree
// while preserving full prefixed element and attribute names (e.g. "ac:structured-macro").
func ToHTMLNode(root *Node) *html.Node {
	doc := &html.Node{Type: html.DocumentNode}
	var convert func(*Node, *html.Node)
	convert = func(n *Node, parent *html.Node) {
		switch n.Kind {
		case TextNode:
			parent.AppendChild(&html.Node{
				Type: html.TextNode,
				Data: n.Text,
			})
		case ElementNode:
			tag := strings.ToLower(n.Name)
			attrs := make([]html.Attribute, 0, len(n.Attrs))
			for _, a := range n.Attrs {
				attrs = append(attrs, html.Attribute{
					Key: strings.ToLower(a.Name),
					Val: a.Value,
				})
			}
			el := &html.Node{
				Type: html.ElementNode,
				Data: tag,
				Attr: attrs,
			}
			parent.AppendChild(el)
			for _, ch := range n.Children {
				convert(ch, el)
			}
		}
	}
	for _, ch := range root.Children {
		convert(ch, doc)
	}
	return doc
}
