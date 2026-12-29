package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/risulongmemory/archive-center-go/internal/store"
)

func pageOf(t *testing.T, text string) *html.Node {
	t.Helper()
	page, err := parseDiscoveryHTML([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return page
}

func pageSections(t *testing.T, body []byte) []map[string]any {
	t.Helper()
	sections, err := discoveryHTMLSections(body)
	if err != nil {
		t.Fatal(err)
	}
	return sections
}

// told is a section as "p1#id prose [headings] text {anchor=href}".
func told(sections []map[string]any) []string {
	out := []string{}
	for _, section := range sections {
		locator := mapFromAny(section["locator"])
		line := fmt.Sprint(locator["type"], locator["value"])
		if id, ok := locator["id"]; ok {
			line += fmt.Sprint("#", id)
		}
		line += fmt.Sprint(" ", section["section_kind"])
		if path, ok := section["heading_path"]; ok {
			line += fmt.Sprint(" [", path, "]")
		}
		line += fmt.Sprint(" ", section["excerpt"])
		if anchors, ok := section["anchors"]; ok {
			for _, anchor := range sliceMapFromAny(anchors) {
				line += fmt.Sprintf(" {%v=%v}", anchor["text"], anchor["href"])
			}
		}
		out = append(out, line)
	}
	return out
}

func TestDiscoveryPageIsReadWhole(t *testing.T) {
	both := []string{"p1 prose one", "p2 prose two"}
	for name, tc := range map[string]struct {
		page string
		want []string
	}{
		"nothing":               {"", []string{}},
		"plain":                 {`<p>one</p><p>two</p>`, both},
		"no end tags":           {`<p>one<p>two`, both},
		"capitals":              {`<P>one</p><p>two</P>`, both},
		"a stray end tag":       {`<body><p>one</p></div></span><p>two</p></body>`, both},
		"crossed tags":          {`<p><b><i>one</b></i></p><p>two</p>`, both},
		"< in a script":         {`<head><script>if (a < b && c<d) { x("</div>") }</script></head><p>one</p><p>two</p>`, both},
		"< in a style":          {`<style>a > b { content: "<" }</style><p>one</p><p>two</p>`, both},
		"-- in a comment":       {`<!-- a -- <p>hidden</p> --><p>one</p><p>two</p>`, both},
		"attributes of scripts": {`<div @click="x" :a="b" disabled><p class=x data-y>one</p></div><p>two</p>`, both},
		"an XML declaration":    {`<?xml version="1.0" encoding="utf-8"?><!DOCTYPE html><p>one</p><p>two</p>`, both},
		"cut off":               {`<p>one</p><p>two</p><p cla`, both},
		"< in a text":           {`<p>a < b &amp; c &unknown; d&nbsp;e &#48120;</p>`, []string{"p1 prose a < b & c &unknown; d e 미"}},
		"words stay whole":      {`<p>Mi<b>na</b><sup>[1]</sup>는 <a href=" /r ">Ro<i>wan</i></a>을<br>본다<img src=x>.</p>`, []string{"p1 prose Mina[1]는 Rowan을 본다 . {Rowan=/r}"}},
		"anchors":               {`<a href="/out">out</a><p><a>bare</a><a href="/empty"> </a><a href="/x">x</a></p><p>none</p>`, []string{"text1 prose out", "p1 prose bare x {bare=} {x=/x}", "p2 prose none"}},
		"kinds": {`<title>Tale</title><h1 id=" top ">Mina</h1><ul><li>item</li></ul><table><tr><th>age</th><td>12</td></tr></table><figure><figcaption>portrait</figcaption></figure>`,
			[]string{"title1 heading Tale", "h11#top heading [Mina] Mina", "li1 list_item [Mina] item", "th1 table_cell [Mina] age", "td1 table_cell [Mina] 12", "figcaption1 caption [Mina] portrait"}},
		"headings": {`<h2>Mina</h2><h3>Past</h3><p>a</p><h2>Rowan</h2><p>b</p><h2>Mina</h2><p>c</p><h6>deep</h6><p>d</p><h1>all</h1><p>e</p>`,
			[]string{"h21 heading [Mina] Mina", "h31 heading [Mina > Past] Past", "p1 prose [Mina > Past] a", "h22 heading [Rowan] Rowan", "p2 prose [Rowan] b", "p3 prose [Mina] c", "h61 heading [Mina > deep] deep", "p4 prose [Mina > deep] d", "h11 heading [all] all", "p5 prose [all] e"}},
		"title is the heading too": {`<title>Mina</title><h1>Mina</h1><p>a</p>`, []string{"title1 heading Mina", "p1 prose [Mina] a"}},
		"repeated":                 {`<p>Same text.</p><p>same, TEXT</p><p>...</p><p></p><div>Same text</div><p>new</p>`, []string{"p1 prose Same text.", "p5 prose new"}},
		"nested items": {`<ul><li id=a>A <a href=/a>a</a><ul><li>B</li><li><a href=/c>C</a></li></ul>tail</li><li>D</li></ul>`,
			[]string{"li1#a list_item A a {a=/a}", "li2 list_item B", "li3 list_item C {C=/c}", "li1.2#a list_item tail", "li4 list_item D"}},
		"a table in a cell":    {`<table><tr><td>out<table><tr><th>k</th><td>v</td></tr></table></td></tr></table>`, []string{"td1 table_cell out", "th1 table_cell k", "td2 table_cell v"}},
		"a paragraph in a row": {`<table><tr><td><p>one</p><p>two</p></td></tr></table><li><p>three</p></li>`, []string{"td1 table_cell one two", "li1 list_item three"}},
		"text without tags":    {`first <b>text</b><div>second</div><main>third<h2>head</h2>fourth</main>fifth`, []string{"text1 prose first text second", "text2 prose third", "h21 heading [head] head", "text3 prose [head] fourth", "text4 prose [head] fifth"}},
		"what is left out": {`<nav><p>n</p></nav><footer>f</footer><aside>a</aside><form>f</form><button>b</button><select><option>o</option></select><dialog>d</dialog><noscript><p>ns</p></noscript>` +
			`<svg><title>s</title></svg><template><p>t</p></template><textarea><p>ta</textarea><iframe><p>if</iframe><div class="x Side-Bar sidebar"><p>s</p></div><div id="comments">c</div><div role=navigation>r</div><p>one <button>press</button>more</p>`,
			[]string{"p1 prose one more"}},
		"class words elsewhere": {`<html class=menu><body class="search"><main id=menu><article class=comment><section class=login><div data-x=menu class="researcher"><p>one</p></div></section></article></main></body></html>`, []string{"p1 prose one"}},
		"boilerplate divides":   {`before<div class=ads>buy</div>after`, []string{"text1 prose before", "text2 prose after"}},
	} {
		if got := told(pageSections(t, []byte(tc.page))); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, tc.want)
		}
	}
	for tag := range discoveryHTMLIgnored {
		if got := told(pageSections(t, []byte("<p>one</p><"+tag+">hidden</"+tag+"><p>two</p>"))); !reflect.DeepEqual(got, both) {
			t.Errorf("%s: %q", tag, got)
		}
	}
	for _, word := range strings.Fields("navigation navbar menu menubar sidebar footer toolbar breadcrumb breadcrumbs pagination search login signup share comments comment advertisement ads") {
		if got := told(pageSections(t, []byte("<p>one</p><div class='x-"+strings.ToUpper(word)+"'>hidden</div><p>two</p>"))); !reflect.DeepEqual(got, both) {
			t.Errorf("%s: %q", word, got)
		}
	}
}

func TestDiscoveryPageWithLongTexts(t *testing.T) {
	a, b := strings.Repeat("가", 800), strings.Repeat("나", 800)
	got := told(pageSections(t, []byte("<h2>"+a+b+"</h2><p id=x>"+b+a+"끝</p>"+strings.Repeat("다", 801))))
	want := []string{"h21 heading [" + a + "] " + a, "h21.2 heading [" + a + "] " + b, "p1.3#x prose [" + a + "] 끝", "text1 prose [" + a + "] " + strings.Repeat("다", 800), "text2 prose [" + a + "] 다"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%d sections: %.200q", len(got), got)
	}
}

func TestDiscoveryPageTooDeep(t *testing.T) {
	deep := "<html>" + strings.Repeat("<div>", 600) + "<title>x</title>text"
	if got, err := discoveryHTMLSections([]byte(deep)); got != nil || err == nil || !strings.Contains(err.Error(), "could not be read") {
		t.Errorf("%v %v", got, err)
	}
	if got := told(pageSections(t, []byte(strings.Repeat("<div>", 500)+"text"))); !reflect.DeepEqual(got, []string{"text1 prose text"}) {
		t.Errorf("%v", got)
	}
	if got, err := referenceDocumentExtractionText(deep); got != "" || err == nil {
		t.Errorf("%q %v", got, err)
	}
	if got := referenceDocumentTitle(store.ReferenceDocument{RawText: deep, SourceURI: "https://wiki.example/w/Mina_R"}); got != "Mina R" {
		t.Errorf("title %q", got)
	}
	st := &discoveryStore{stored: []store.ReferenceDocument{{DocumentID: "doc-9", ContentHash: "a", RawRetention: "full", RawText: deep}}}
	seen := map[string]any{"observations": []any{map[string]any{"document_sha256": "a", "media_type": "text/html"}}}
	if got, err := sourceDiscoverySectionsFromStoredDocuments(context.Background(), st, store.SourceDiscoveryInput{}, seen); got != nil || err == nil || !strings.Contains(err.Error(), "doc-9") {
		t.Errorf("%v %v", got, err)
	}
	// The job stops before the document counts as being extracted.
	srv, _ := discoveryServer(st)
	if got, err := srv.runReferenceExtractionJob(context.Background(), st, &st.stored[0], completeTurnExtractionConfig{}, false, func(map[string]any) {}); got != nil || err == nil || len(st.parsed) != 0 {
		t.Errorf("%v %v %v", got, err, st.parsed)
	}
}

func TestDiscoveryPageLinksAndImages(t *testing.T) {
	base, _ := url.Parse("https://Wiki.example/a/b")
	page := `<a>none</a><a href="">empty</a><a href="mailto:x@wiki.example">mail</a><a href="http://%zz/">broken</a><a href="https://other.example/">other</a><a href="https://wiki.example./dot">dot</a><a name=x href=" c?d=1#e ">c</a><A HREF="https://wiki.EXAMPLE/a/c?d=1">again</A>`
	for i := range 30 {
		page += fmt.Sprintf("<p><a href='/%d'>x</a>", i)
	}
	got := discoveryHTMLInternalLinks(base, pageOf(t, page))
	if len(got) != 20 || got[0] != "https://wiki.example./dot" || got[1] != "https://Wiki.example/a/c?d=1" || got[2] != "https://Wiki.example/0" || got[19] != "https://Wiki.example/17" {
		t.Errorf("%d links %v", len(got), got)
	}
	images := discoveryHTMLImageAssets(base, pageOf(t, `<img><img src="ftp://x.example/a"><img src="data:x"><noscript><img src="/lazy.png" alt=" A  b "></noscript></div><img src="/lazy.png#2"><svg><image href="/no.png"/></svg><img src="//cdn.example/2"><img src=3><img src=4>`))
	want := []map[string]any{{"url": "https://Wiki.example/lazy.png", "alt": "A b"}, {"url": "https://cdn.example/2", "alt": ""}, {"url": "https://Wiki.example/a/3", "alt": ""}}
	if !reflect.DeepEqual(images, want) {
		t.Errorf("images %v", images)
	}
	if links, images := discoveryHTMLInternalLinks(base, pageOf(t, "")), discoveryHTMLImageAssets(base, pageOf(t, "")); links == nil || images == nil || len(links)+len(images) != 0 {
		t.Errorf("%v %v", links, images)
	}
}

func TestDiscoveryUTF8(t *testing.T) {
	korean := "\xb9\xcc\xb3\xaa" // 미나 in EUC-KR
	for name, tc := range map[string]struct{ body, kind, want, refused string }{
		"UTF-8":                   {"미나", "text/html", "미나", ""},
		"UTF-8 whatever is said":  {"미나", "text/html; charset=euc-kr", "미나", ""},
		"nothing":                 {"", "", "", ""},
		"a byte order mark":       {"\ufeff미나", "", "미나", ""},
		"the server names it":     {korean, "text/html; charset=EUC-KR", "미나", ""},
		"the page names it":       {`<meta charset="euc-kr">` + korean, "text/html", `<meta charset="euc-kr">미나`, ""},
		"UTF-16":                  {"\xff\xfe\xf8\xbb\x98\xb0", "text/plain", "미나", ""},
		"ISO-2022-JP":             {"\x1b$B$\"\x1b(B", "text/plain; charset=iso-2022-jp", "あ", ""},
		"an escape in ASCII":      {"a\x1bb", "text/plain; charset=utf-8", "a\x1bb", ""},
		"Western, named":          {`<meta charset="iso-8859-1">caf` + "\xe9", "", `<meta charset="iso-8859-1">café`, ""},
		"Western, by the server":  {"caf\xe9", "text/plain; charset=windows-1252", "café", ""},
		"not named":               {korean, "text/html", "", "names no other charset"},
		"named too late":          {strings.Repeat(" ", 1024) + `<meta charset="euc-kr">` + korean, "text/html", "", "names no other charset"},
		"an unknown name":         {korean, "text/html; charset=nonsense", "", "names no other charset"},
		"browsers refuse it too":  {korean, "text/html; charset=iso-2022-kr", "", "cannot be read"},
		"one broken byte":         {"미\xff나", "text/html; charset=utf-8", "미\ufffd나", ""},
		"a broken byte in Korean": {korean + "\xff", "text/html; charset=euc-kr", "미나\ufffd", ""},
	} {
		got, err := discoveryUTF8([]byte(tc.body), tc.kind)
		if string(got) != tc.want || (err == nil) != (tc.refused == "") || !strings.Contains(errorString(err), tc.refused) {
			t.Errorf("%s: %q %v", name, got, err)
		}
		if err != nil && discoveryFetchErrorCode(err) != "unsupported_content_type" {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDiscoveryFetchTellsUnreadableTexts(t *testing.T) {
	fakeInternet(t, map[string][]string{"wiki.example": {"93.184.216.34"}}, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/korean":
			w.Header().Set("Content-Type", "text/html; charset=euc-kr")
			w.Write([]byte("<title>\xb9\xcc\xb3\xaa</title>"))
		case "/unknown":
			w.Header().Set("Content-Type", "text/plain")
			w.Write([]byte("\xb9\xcc\xb3\xaa"))
		case "/json":
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"a":`))
		case "/deep":
			w.Header().Set("Content-Type", "text/html")
			w.Write([]byte(strings.Repeat("<div>", 600)))
		}
	})
	fetch := func(path string) (map[string]any, []map[string]any, error) {
		return fetchDiscoverySource(context.Background(), store.SourceDiscoverySource{URL: "http://wiki.example" + path})
	}
	got, sections, err := fetch("/korean")
	if err != nil || got["document_title"] != "미나" || got["_raw_body"] != "<title>미나</title>" || got["byte_length"] != 19 || !reflect.DeepEqual(told(sections), []string{"title1 heading 미나"}) {
		t.Errorf("%v %v %v", got, sections, err)
	}
	for path, want := range map[string]string{"/unknown": "names no other charset", "/json": "not valid JSON", "/deep": "could not be read"} {
		if got, sections, err := fetch(path); got != nil || sections != nil || err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v %v %v", path, got, sections, err)
		}
	}
}

func TestDiscoverySectionsOfTexts(t *testing.T) {
	long := strings.Repeat("a", 798)
	for name, tc := range map[string]struct {
		body, kind string
		want       []string
	}{
		"JSON":       {`{ "b": 1, "a": "x" }`, "application/json", []string{`json_document$ <nil> {"a":"x","b":1}`}},
		"long JSON":  {`"` + long + `b"`, "application/ld+json", []string{`json_document$ <nil> "` + long + `b`, `json_document$.chunk.2 <nil> "`}},
		"paragraphs": {"one\r\n\r\n\n\n" + long + "bcd\n\nlast\nline", "text/plain", []string{"paragraph1 <nil> one", "paragraph3 <nil> " + long + "bc", "paragraph3.2 <nil> d", "paragraph4 <nil> last line"}},
		"a page":     {"<p>one", "text/html", []string{"p1 prose one"}},
		"nothing":    {"", "text/plain", []string{}},
	} {
		if got, err := discoverySections([]byte(tc.body), tc.kind); err != nil || !reflect.DeepEqual(told(got), tc.want) {
			t.Errorf("%s: %v %q", name, err, told(got))
		}
	}
	for _, broken := range []string{"", "{", "{} x"} {
		if got, err := discoverySections([]byte(broken), "application/json"); got != nil || !errors.Is(err, errDiscoveryJSON) {
			t.Errorf("%q: %v %v", broken, got, err)
		}
	}
}

// Only links and pictures count, not everything with an address.
func TestDiscoveryPageOtherAddresses(t *testing.T) {
	base, _ := url.Parse("https://wiki.example/")
	page := pageOf(t, `<link href="/style.css"><script src="/code.js"></script><p>a</p><a href="/a">A</a><img src="/i.png"><iframe src="/frame"></iframe>`)
	if links := discoveryHTMLInternalLinks(base, page); len(links) != 1 || links[0] != "https://wiki.example/a" {
		t.Errorf("%v", links)
	}
	if images := discoveryHTMLImageAssets(base, page); len(images) != 1 || images[0]["url"] != "https://wiki.example/i.png" {
		t.Errorf("%v", images)
	}
	sections := pageSections(t, []byte(`<p>plain</p><p><a href="/x"> </a>empty link</p><p><a href="/a">A</a></p>`))
	for i, want := range []bool{false, false, true} {
		if _, linked := sections[i]["anchors"]; linked != want {
			t.Errorf("%v", sections[i])
		}
	}
}
