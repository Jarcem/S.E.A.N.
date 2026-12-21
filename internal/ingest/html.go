package ingest

import (
	"bytes"
	"fmt"
	"strings"
	"unicode"

	"golang.org/x/net/html"
)

// htmlBlockElements start on a new line. Table rows and cells are handled
// separately so each cell becomes a tab-separated field.
var htmlBlockElements = map[string]bool{
	"address": true, "article": true, "aside": true, "blockquote": true,
	"caption": true, "dd": true, "details": true, "dialog": true,
	"div": true, "dl": true, "dt": true, "fieldset": true,
	"figcaption": true, "figure": true, "footer": true, "form": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true,
	"h6": true, "header": true, "hgroup": true, "li": true, "main": true,
	"nav": true, "ol": true, "p": true, "pre": true, "section": true,
	"summary": true, "table": true, "ul": true,
}

// htmlSkipElements never contribute readable text.
var htmlSkipElements = map[string]bool{
	"head": true, "script": true, "style": true, "noscript": true,
	"template": true, "svg": true, "iframe": true,
}

// parseHTML strips markup and decodes entities using the tolerant HTML5
// tokenizer from golang.org/x/net/html. Script/style content, attributes
// (including link targets) and comments are not part of the extracted text.
// The document title, when present, leads the text as its own block and is
// also reported as Metadata["title"]. Table cells are tab-separated.
func parseHTML(data []byte) (*Document, error) {
	data = bytes.ToValidUTF8(data, []byte("\uFFFD"))
	root, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: parsing HTML: %v", ErrMalformed, err)
	}
	title := htmlDocumentTitle(root)
	var b strings.Builder
	walkHTML(root, &b)
	text := strings.ToValidUTF8(normalizeExtractedText(b.String()), "\uFFFD")
	meta := map[string]string{}
	if title != "" {
		meta["title"] = title
		// The document title is useful searchable evidence, so it leads the
		// text as its own block in addition to being reported as metadata.
		if text == "" {
			text = title
		} else {
			text = title + "\n\n" + text
		}
	}
	return &Document{Text: text, MIME: MIMEHTML, Metadata: meta}, nil
}

// walkHTML performs an explicit-stack pre-order traversal. An explicit stack
// avoids recursion limits on hostile deeply nested markup.
func walkHTML(root *html.Node, b *strings.Builder) {
	type frame struct {
		node    *html.Node
		exiting bool
	}
	stack := []frame{{node: root}}
	preDepth := 0
	cellDepth := 0
	pushChildren := func(n *html.Node) {
		children := make([]*html.Node, 0, 8)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			children = append(children, c)
		}
		for i := len(children) - 1; i >= 0; i-- {
			stack = append(stack, frame{node: children[i]})
		}
	}
	newline := func() {
		if cellDepth > 0 {
			b.WriteByte(' ')
		} else {
			b.WriteByte('\n')
		}
	}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n := f.node
		if n == nil {
			continue
		}
		if f.exiting {
			tag := strings.ToLower(n.Data)
			switch tag {
			case "pre":
				if preDepth > 0 {
					preDepth--
				}
			case "td", "th":
				if cellDepth > 0 {
					cellDepth--
				}
				b.WriteByte('\t')
			case "tr":
				newline()
			}
			if htmlBlockElements[tag] {
				newline()
			}
			continue
		}
		switch n.Type {
		case html.TextNode:
			if preDepth > 0 {
				b.WriteString(n.Data)
			} else {
				appendCollapsedHTML(b, n.Data)
			}
			continue
		case html.ElementNode:
			tag := strings.ToLower(n.Data)
			if tag == "title" || htmlSkipElements[tag] {
				continue
			}
			switch tag {
			case "br", "hr":
				newline()
				continue
			case "td", "th":
				cellDepth++
			}
			if htmlBlockElements[tag] {
				newline()
			}
			if tag == "pre" {
				preDepth++
			}
			stack = append(stack, frame{node: n, exiting: true})
			pushChildren(n)
		default:
			pushChildren(n)
		}
	}
}

// collapseHTMLWhitespace collapses every run of Unicode whitespace to one
// ASCII space, keeping a leading and/or trailing space (which appendCollapsedHTML
// turns into the separator between adjacent inline elements).
func collapseHTMLWhitespace(s string) string {
	var b strings.Builder
	pendingSpace := false
	for _, r := range s {
		if unicode.IsSpace(r) {
			pendingSpace = true
			continue
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
	}
	if pendingSpace {
		b.WriteByte(' ')
	}
	return b.String()
}

// appendCollapsedHTML appends text without doubling spaces across adjacent
// inline nodes and without leaving a space at the start of a line.
func appendCollapsedHTML(b *strings.Builder, s string) {
	cs := collapseHTMLWhitespace(s)
	if cs == "" {
		return
	}
	cur := b.String()
	if cur == "" || strings.HasSuffix(cur, "\n") || strings.HasSuffix(cur, " ") || strings.HasSuffix(cur, "\t") {
		cs = strings.TrimLeft(cs, " ")
	}
	if cs != "" {
		b.WriteString(cs)
	}
}

func htmlDocumentTitle(root *html.Node) string {
	if head := findHTMLNode(root, "head"); head != nil {
		if title := findHTMLNode(head, "title"); title != nil {
			if t := htmlNodeText(title); t != "" {
				return t
			}
		}
	}
	if title := findHTMLNode(root, "title"); title != nil {
		return htmlNodeText(title)
	}
	return ""
}

func findHTMLNode(root *html.Node, tag string) *html.Node {
	stack := []*html.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == nil {
			continue
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) {
			return n
		}
		for c := n.LastChild; c != nil; c = c.PrevSibling {
			stack = append(stack, c)
		}
	}
	return nil
}

func htmlNodeText(root *html.Node) string {
	var b strings.Builder
	stack := []*html.Node{root}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == nil {
			continue
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.LastChild; c != nil; c = c.PrevSibling {
			stack = append(stack, c)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}
