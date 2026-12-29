package httpapi

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// discoveryUTF8 turns a downloaded text into UTF-8. It goes by the charset that
// the server or the page names; other bytes are refused instead of guessed at.
func discoveryUTF8(body []byte, contentType string) ([]byte, error) {
	if utf8.Valid(body) && !bytes.ContainsRune(body, '\x1b') { // ISO-2022 is ASCII with escapes
		return bytes.TrimPrefix(body, []byte("\ufeff")), nil
	}
	encoding, name, certain := charset.DetermineEncoding(body, contentType)
	start := bytes.ToLower(body[:min(len(body), 1024)])
	if !certain && name == "windows-1252" && !bytes.Contains(start, []byte("charset")) {
		return nil, discoveryRefusal{discoveryWrongType, "source text is not UTF-8 and names no other charset"}
	}
	decoded, err := encoding.NewDecoder().Bytes(body)
	if err != nil || name == "replacement" { // a charset that browsers do not read either
		return nil, discoveryRefusal{discoveryWrongType, "source text has a charset that cannot be read"}
	}
	return bytes.ToValidUTF8(bytes.TrimPrefix(decoded, []byte("\ufeff")), []byte("\ufffd")), nil
}

// parseDiscoveryHTML reads a page the way browsers do: broken markup never ends
// it early. Only a page nested deeper than 512 elements is refused.
func parseDiscoveryHTML(body []byte) (*html.Node, error) {
	// Without scripting the content of noscript is read too: images are often there.
	page, err := html.ParseWithOptions(bytes.NewReader(body), html.ParseOptionEnableScripting(false))
	if err != nil {
		return nil, fmt.Errorf("source HTML could not be read: %w", err)
	}
	return page, nil
}

func discoveryHTMLAttribute(element *html.Node, name string) string {
	for _, attr := range element.Attr {
		if attr.Key == name {
			return strings.TrimSpace(attr.Val)
		}
	}
	return ""
}

// discoveryHTMLReference is the address that an attribute names, "" if it is no
// web address.
func discoveryHTMLReference(base *url.URL, value string) *url.URL {
	ref, err := url.Parse(value)
	if err != nil || value == "" {
		return nil
	}
	resolved := base.ResolveReference(ref)
	if resolved.Scheme != "http" && resolved.Scheme != "https" {
		return nil
	}
	return resolved
}

func discoveryHTMLInternalLinks(base *url.URL, page *html.Node) []string {
	out := []string{}
	seen := map[string]bool{}
	host := strings.TrimSuffix(base.Hostname(), ".")
	for node := range page.Descendants() {
		if node.Type != html.ElementNode || node.Data != "a" {
			continue
		}
		link := discoveryHTMLReference(base, discoveryHTMLAttribute(node, "href"))
		if link == nil || !strings.EqualFold(strings.TrimSuffix(link.Hostname(), "."), host) {
			continue
		}
		link.Fragment = ""
		key := canonicalDiscoveryURL(link.String())
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if out = append(out, link.String()); len(out) == 20 {
			break
		}
	}
	return out
}

func discoveryHTMLImageAssets(base *url.URL, page *html.Node) []map[string]any {
	out := []map[string]any{}
	seen := map[string]bool{}
	for node := range page.Descendants() {
		if node.Type != html.ElementNode || node.Data != "img" {
			continue
		}
		image := discoveryHTMLReference(base, discoveryHTMLAttribute(node, "src"))
		if image == nil {
			continue
		}
		key := canonicalDiscoveryURL(image.String())
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, map[string]any{"url": image.String(), "alt": boundedDiscoveryText(discoveryHTMLAttribute(node, "alt"))})
		if len(out) == 3 {
			break
		}
	}
	return out
}

func discoveryHTMLSections(body []byte) ([]map[string]any, error) {
	page, err := parseDiscoveryHTML(body)
	if err != nil {
		return nil, err
	}
	return discoveryPageSections(page), nil
}

var (
	// What is a section of its own, by what kind it is.
	discoveryHTMLBlocks = map[string]string{
		"title": "heading", "h1": "heading", "h2": "heading", "h3": "heading", "h4": "heading", "h5": "heading", "h6": "heading",
		"p": "prose", "li": "list_item", "td": "table_cell", "th": "table_cell", "figcaption": "caption",
	}
	discoveryHTMLIgnored = map[string]bool{
		"script": true, "style": true, "noscript": true, "svg": true, "template": true, "nav": true, "footer": true, "aside": true,
		"form": true, "button": true, "select": true, "option": true, "dialog": true, "textarea": true, "iframe": true, "noembed": true, "noframes": true,
	}
	// Text outside the blocks ends with one of these.
	discoveryHTMLContainers = map[string]bool{"div": true, "main": true, "article": true, "section": true, "body": true, "html": true}
	// Within a word: the text before and after belongs together.
	discoveryHTMLInline = map[string]bool{
		"a": true, "abbr": true, "b": true, "bdi": true, "bdo": true, "big": true, "cite": true, "code": true, "data": true, "del": true, "dfn": true,
		"em": true, "font": true, "i": true, "ins": true, "kbd": true, "label": true, "mark": true, "q": true, "rb": true, "rp": true, "rt": true, "ruby": true,
		"s": true, "samp": true, "small": true, "span": true, "strike": true, "strong": true, "sub": true, "sup": true, "time": true, "tt": true, "u": true,
		"var": true, "wbr": true,
	}
)

// discoveryPageSections divides a page into its headings, paragraphs, list items
// and table cells, each with the headings above it. Navigation, forms and the
// like are left out, and so is a text that came before.
func discoveryPageSections(page *html.Node) []map[string]any {
	d := discoveryHTMLDivider{sections: []map[string]any{}, counts: map[string]int{}, seen: map[string]bool{}, headings: make([]string, 6)}
	d.read(page)
	d.finish()
	return d.sections
}

// discoveryHTMLBlock is the part of the page that is being read.
type discoveryHTMLBlock struct {
	tag, id string // no tag: text outside the blocks
	number  int
	chunks  int
	text    strings.Builder
	anchors []map[string]any
}

type discoveryHTMLDivider struct {
	sections []map[string]any
	counts   map[string]int
	seen     map[string]bool
	headings []string
	block    discoveryHTMLBlock
}

func (d *discoveryHTMLDivider) read(node *html.Node) {
	if node.Type == html.TextNode {
		d.block.text.WriteString(node.Data)
		return
	}
	tag := node.Data
	if node.Type != html.ElementNode {
		tag = ""
	} else if discoveryHTMLIgnored[tag] || discoveryHTMLBoilerplate(node) {
		d.block.text.WriteByte(' ')
		if d.block.tag == "" {
			d.finish()
		}
		return
	}
	if discoveryHTMLBlocks[tag] != "" && (d.block.tag == "" || discoveryHTMLBlocks[tag] == discoveryHTMLBlocks[d.block.tag]) {
		// An item inside an item divides the outer one.
		d.finish()
		outer := d.block
		d.counts[tag]++
		d.block = discoveryHTMLBlock{tag: tag, id: discoveryHTMLAttribute(node, "id"), number: d.counts[tag]}
		d.readChildren(node)
		d.finish()
		d.block = discoveryHTMLBlock{tag: outer.tag, id: outer.id, number: outer.number, chunks: outer.chunks}
		return
	}
	inline := discoveryHTMLInline[tag]
	if !inline {
		d.block.text.WriteByte(' ')
	}
	before := d.block.text.Len()
	d.readChildren(node)
	if tag == "a" && d.block.tag != "" && d.block.text.Len() > before {
		if text := strings.Join(strings.Fields(d.block.text.String()[before:]), " "); text != "" {
			d.block.anchors = append(d.block.anchors, map[string]any{"text": text, "href": discoveryHTMLAttribute(node, "href")})
		}
	}
	if !inline {
		d.block.text.WriteByte(' ')
	}
	if d.block.tag == "" && discoveryHTMLContainers[tag] {
		d.finish()
	}
}

func (d *discoveryHTMLDivider) readChildren(node *html.Node) {
	for child := range node.ChildNodes() {
		d.read(child)
	}
}

// finish makes sections of the text read so far.
func (d *discoveryHTMLDivider) finish() {
	block := &d.block
	for index, excerpt := range discoveryTextChunks(block.text.String(), 800) {
		if level := discoveryHTMLHeadingLevel(block.tag); level > 0 && index == 0 {
			d.headings[level-1] = excerpt
			clear(d.headings[level:])
		}
		block.chunks++
		signature := normalizeDiscoveryAnalysisText(excerpt)
		if signature == "" || d.seen[signature] {
			continue
		}
		d.seen[signature] = true
		var locator map[string]any
		kind := discoveryHTMLBlocks[block.tag]
		if block.tag == "" {
			kind = "prose"
			d.counts["text"]++
			locator = map[string]any{"type": "text", "value": fmt.Sprint(d.counts["text"])}
		} else {
			locator = map[string]any{"type": block.tag, "value": fmt.Sprint(block.number)}
			if block.chunks > 1 {
				locator["value"] = fmt.Sprintf("%d.%d", block.number, block.chunks)
			}
			if block.id != "" {
				locator["id"] = block.id
			}
		}
		section := map[string]any{"locator": locator, "excerpt": excerpt, "section_kind": kind}
		if path := discoveryHTMLHeadingPath(d.headings); path != "" {
			section["heading_path"] = path
		}
		if len(block.anchors) > 0 {
			section["anchors"] = mapsToAny(block.anchors)
		}
		d.sections = append(d.sections, section)
	}
	block.text.Reset()
	block.anchors = nil
}

func discoveryHTMLHeadingLevel(tag string) int {
	return slices.Index([]string{"h1", "h2", "h3", "h4", "h5", "h6"}, tag) + 1
}

func discoveryHTMLHeadingPath(headings []string) string {
	return strings.Join(slices.DeleteFunc(slices.Clone(headings), func(heading string) bool { return heading == "" }), " > ")
}

func discoveryHTMLBoilerplate(element *html.Node) bool {
	// Theme classes on document roots often contain UI words such as
	// "search" or "menu" even though the element contains the article body.
	// Only descendants may be classified as boilerplate from CSS metadata.
	switch element.Data {
	case "html", "body", "main", "article", "section":
		return false
	}
	for _, name := range []string{"class", "id", "role"} {
		for _, word := range strings.FieldsFunc(strings.ToLower(discoveryHTMLAttribute(element, name)), func(r rune) bool {
			return !(unicode.IsLetter(r) || unicode.IsNumber(r))
		}) {
			switch word {
			case "navigation", "navbar", "menu", "menubar", "sidebar", "footer", "toolbar", "breadcrumb", "breadcrumbs", "pagination", "search", "login", "signup", "share", "comments", "comment", "advertisement", "ads":
				return true
			}
		}
	}
	return false
}

var errDiscoveryJSON = errors.New("source is not valid JSON")
