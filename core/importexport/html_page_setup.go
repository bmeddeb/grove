package importexport

import (
	"fmt"
	stdhtml "html"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/bmeddeb/grove/core/document"
)

func exportHTMLPage(content string, setup *document.PageSetup) string {
	var b strings.Builder
	b.WriteString(`<section data-grove-page="1"`)
	for _, field := range htmlPageFields(setup) {
		fmt.Fprintf(&b, ` %s="%d"`, field.name, *field.target)
	}
	fmt.Fprintf(&b, ` style="box-sizing:border-box;max-width:100%%;width:%s;min-height:%s;padding:%s %s %s %s">`,
		twipPoints(setup.WidthTwips), twipPoints(setup.HeightTwips), twipPoints(setup.MarginTopTwips),
		twipPoints(setup.MarginRightTwips), twipPoints(setup.MarginBottomTwips), twipPoints(setup.MarginLeftTwips))
	if setup.Header != "" {
		b.WriteString(`<header style="white-space:pre-wrap">` + stdhtml.EscapeString(setup.Header) + `</header>`)
	}
	b.WriteString(`<div>` + content + `</div>`)
	if setup.Footer != "" {
		b.WriteString(`<footer style="white-space:pre-wrap">` + stdhtml.EscapeString(setup.Footer) + `</footer>`)
	}
	b.WriteString(`</section>`)
	return b.String()
}

func twipPoints(value int) string {
	return strconv.FormatFloat(float64(value)/20, 'f', -1, 64) + "pt"
}

type htmlPageField struct {
	name   string
	target *int
}

func htmlPageFields(setup *document.PageSetup) []htmlPageField {
	return []htmlPageField{
		{"data-width-twips", &setup.WidthTwips}, {"data-height-twips", &setup.HeightTwips},
		{"data-margin-top-twips", &setup.MarginTopTwips}, {"data-margin-right-twips", &setup.MarginRightTwips},
		{"data-margin-bottom-twips", &setup.MarginBottomTwips}, {"data-margin-left-twips", &setup.MarginLeftTwips},
	}
}

// The Grove export wrapper carries validated dimensions separately from its
// presentation. Ordinary HTML still uses the existing block sanitizer.
func readHTMLPage(body *html.Node) (*html.Node, *document.PageSetup) {
	var wrapper *html.Node
	for child := body.FirstChild; child != nil; child = child.NextSibling {
		if ignorableHTMLPageSpace(child) {
			continue
		}
		if wrapper != nil || child.Type != html.ElementNode || child.Namespace != "" || child.Data != "section" || attr(child, "data-grove-page") != "1" {
			return nil, nil
		}
		wrapper = child
	}
	if wrapper == nil {
		return nil, nil
	}
	setup := &document.PageSetup{}
	for _, field := range htmlPageFields(setup) {
		value, err := strconv.Atoi(attr(wrapper, field.name))
		if err != nil {
			return nil, nil
		}
		*field.target = value
	}
	if document.ValidatePageSetup(setup) != nil {
		return nil, nil
	}

	var content *html.Node
	var seenHeader, seenFooter bool
	for child := wrapper.FirstChild; child != nil; child = child.NextSibling {
		if ignorableHTMLPageSpace(child) {
			continue
		}
		if child.Type != html.ElementNode || child.Namespace != "" {
			return nil, nil
		}
		switch {
		case child.Data == "header" && !seenHeader && content == nil:
			var ok bool
			setup.Header, ok = plainHTMLPageText(child)
			if !ok {
				return nil, nil
			}
			seenHeader = true
		case child.Data == "div" && content == nil:
			content = child
		case child.Data == "footer" && content != nil && !seenFooter:
			var ok bool
			setup.Footer, ok = plainHTMLPageText(child)
			if !ok {
				return nil, nil
			}
			seenFooter = true
		default:
			return nil, nil
		}
	}
	if content == nil {
		return nil, nil
	}
	return content, setup
}

func ignorableHTMLPageSpace(node *html.Node) bool {
	return node.Type == html.CommentNode || (node.Type == html.TextNode && strings.Trim(node.Data, " \t\r\n\f") == "")
}

func plainHTMLPageText(node *html.Node) (string, bool) {
	var text strings.Builder
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.TextNode {
			return "", false
		}
		text.WriteString(child.Data)
	}
	return text.String(), true
}
