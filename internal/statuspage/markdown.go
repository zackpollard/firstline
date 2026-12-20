package statuspage

import (
	"bytes"
	"html"
	"html/template"
	"regexp"

	"github.com/microcosm-cc/bluemonday"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	gmhtml "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

var markdown = goldmark.New(
	goldmark.WithExtensions(extension.Linkify, extension.Strikethrough, extension.Table),
	goldmark.WithParserOptions(parser.WithASTTransformers(util.Prioritized(publicText{}, 100))),
	goldmark.WithRendererOptions(gmhtml.WithHardWraps()),
)

// allowed lists every element and attribute that written text may produce. Images
// aren't among them: they would load from elsewhere and could show anything later.
var allowed = func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "strong", "em", "del", "code", "pre", "blockquote", "ul", "ol", "li",
		"h3", "h4", "h5", "h6", "table", "thead", "tbody", "tr", "th", "td")
	p.AllowAttrs("href").OnElements("a")
	p.AllowAttrs("rel").Matching(regexp.MustCompile(`^noopener$`)).OnElements("a")
	p.AllowURLSchemes("http", "https", "mailto")
	p.RequireParseableURLs(true)
	p.RequireNoFollowOnLinks(true)
	return p
}()

// publicText adapts a parsed document to the page around it.
type publicText struct{}

func (publicText) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	var headings []*ast.Heading
	top := 6
	// The walk can't fail, because the visitor never returns an error.
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *ast.Heading:
			headings, top = append(headings, n), min(top, n.Level)
		case *ast.Link, *ast.AutoLink:
			n.SetAttributeString("rel", []byte("noopener"))
		}
		return ast.WalkContinue, nil
	})
	// The page's own headings are levels 1 and 2, so the text's begin at 3.
	for _, h := range headings {
		h.Level = min(h.Level-top+3, 6)
	}
}

// render turns Markdown written by people or the responder into safe HTML.
func render(source string) template.HTML {
	if source == "" {
		return ""
	}
	var out bytes.Buffer
	if err := markdown.Convert([]byte(source), &out); err != nil {
		return template.HTML(html.EscapeString(source)) //nolint:gosec // escaped
	}
	return template.HTML(allowed.SanitizeBytes(out.Bytes())) //nolint:gosec // sanitised
}
