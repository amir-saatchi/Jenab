// Package webpagetest has pages made to cost their reader far more than
// their size, for the tests of what reads pages (TASK-092).
package webpagetest

import (
	"fmt"
	"strings"
)

// Page is one hostile page.
type Page struct {
	Name string
	HTML string
	// Selector is what a test in selector mode matches on it, where that
	// mode is hit too; "" where only the readable mode is.
	Selector string
}

// Para is an ordinary article's text, which each page has too, so its
// readable text isn't empty.
var Para = strings.Repeat("<p>"+strings.Repeat("Some normal text, with words and commas. ", 12)+"</p>", 6)

func page(body string) string {
	return "<html><head><title>Short title</title></head><body>" + body + "</body></html>"
}

// OpenB opens a <b> with many attributes in a paragraph; the parser opens
// it again, with a copy of them, in each paragraph after it. 53 KB of it
// (4000, 4000) kept 751 MB.
func OpenB(attrs, paras int) string {
	return page("<p><b" + Numbered(" a%d", attrs) + ">x" + strings.Repeat("<p>x", paras))
}

// AttributeDivs nests n <div>s with 100 attributes each, no two the same.
// 200 of them, 130 KB, took the readability library 54 s.
func AttributeDivs(n int) string {
	var b strings.Builder
	for i := range n {
		b.WriteString("<div")
		for j := range 100 {
			fmt.Fprintf(&b, " a%d", i*100+j)
		}
		b.WriteString(">")
	}
	return page(b.String() + Para + strings.Repeat("</div>", n))
}

// NestedObjects nests n <object>s in n <div>s, around 100 KB of text. 100
// of them took the readability library 3.5 s, 200 four times that.
func NestedObjects(n int) string {
	return page(strings.Repeat("<div>", n) + strings.Repeat("<object>", n) + "//youtube.com, " + strings.Repeat("some words, here ", (100<<10)/17) +
		strings.Repeat("</object>", n) + strings.Repeat("</div>", n) + Para)
}

// Meta is a <meta> with n bytes of titles in its property and n spaces in
// its content. 100 KB of each took the readability library 1.6 s; the time
// grows with the square.
func Meta(n int) string {
	return page(`<meta property="` + strings.Repeat("dc:title", n/8) + `" content="` + strings.Repeat(" ", n) + `">` + Para)
}

// Ticket are the four pages of TASK-092 as P4-06 measured them.
func Ticket() []Page {
	return []Page{
		{Name: "an open b", HTML: OpenB(4000, 4000), Selector: "body"},
		{Name: "attributes in nested divs", HTML: AttributeDivs(200)},
		{Name: "nested objects", HTML: NestedObjects(100)},
		{Name: "a meta's property", HTML: Meta(100 << 10)},
	}
}

// Products are the pages for which the reader once had bounds of its own
// (P4-06): on each the readability library works for the product of two of
// its parts, such as a title's words and the headings compared with them.
func Products() []Page {
	a, b := Numbered(" a%d=/b.jpg", 25_000), Numbered(" b%d=/b.jpg", 25_000)
	long, heads := strings.Repeat("ab cd ", 5000), strings.Repeat("<h2>w</h2>", 6000)
	article := func(body string) string { return "<body><article>" + Para + body + Para }
	ps := []Page{
		{Name: "noscript after an image", HTML: article("<p><img src=x" + a + "><noscript><img src=y" + b + "></noscript></p>")},
		{Name: "figure", HTML: article("<figure" + a + ">" + strings.Repeat("<b>w</b>", 25_000) + "</figure>")},
		{Name: "title and headings", HTML: article("<title>" + long + "</title>" + heads)},
		{Name: "one h1 as the title", HTML: article(heads + "<h1>" + long + "</h1>")},
		{Name: "nested headings", HTML: article(strings.Repeat("<h2><div>", 200) + strings.Repeat("words, ", 35_000) + strings.Repeat("</div></h2>", 200))},
		{Name: "headings in noscripts", HTML: article("<title>" + long + "</title>" + strings.Repeat("<p><img src=x><noscript><H2><img src=y></H2></noscript></p>", 6000))},
		{Name: "meta title", HTML: article("<meta property=og:title content='" + long + "'>" + heads)},
		{Name: "JSON-LD", HTML: article(`<script type="application/ld+json">{"@context": "https://schema.org", "@type": "Article", "name": "` + long + `"}</script>` + heads)},
	}

	const many = 5000
	pics := Numbered(" a%d=/b.jpg", many)
	ps = append(ps,
		Page{Name: "attributes on every kind of picture", HTML: "<body><p" + pics + ">a</p><img" + pics + "><picture" + pics + "></picture><figure class=c.d data-n=1.5 src=s.jpg" + pics + ">" +
			strings.Repeat("<b>w</b>", 10) + "</figure><noscript><img" + pics + "></noscript>"},
		Page{Name: "a long noscript", HTML: "<body><noscript>" + strings.Repeat("<i>", 16<<10) + "</noscript>" + Para},
		Page{Name: "noscripts in noscripts", HTML: "<body><svg>" + strings.Repeat("<noscript>", 100) + "deep" + strings.Repeat("</noscript>", 100) + "</svg>" + Para},
		// Each is read as a page of its own, with all the text in it.
		Page{Name: "a long text in nested noscripts", HTML: "<body><svg>" + strings.Repeat("<noscript>", 400) + strings.Repeat("&lt;i>w, a=b&lt;/i>", 100<<10) + strings.Repeat("</noscript>", 400) + "</svg>" + Para},
	)

	name := strings.Repeat("t", 1<<20)
	heads = "<h1>a</h1>" + strings.Repeat("<h2>b</h2>", 100)
	ld := func(s string) string { return "<script type='application/ld+json'>" + s + "</script>" + heads }
	return append(ps,
		Page{Name: "a long JSON-LD name", HTML: ld(`{"@type": "Article", "name": "` + name + `"}`)},
		Page{Name: "a long JSON-LD headline in a graph", HTML: ld(`{"@graph": [{"@type": "Article", "headline": "` + name + `"}]}`)},
		Page{Name: "long JSON-LD in CDATA", HTML: ld(` <![CDATA[[{"@type": "Article", "name": "` + name + `"}]]]> `)},
		Page{Name: "long JSON-LD with an element in it", HTML: "<svg>" + strings.Replace(ld(`{"@type": "Article", "name": "`+name+`"}`), name, "<g>"+name+"</g>", 1) + "</svg>" + heads},
		Page{Name: "a long content of a meta's property", HTML: "<meta property='OG : Title' content=" + name + ">" + heads},
		Page{Name: "a long content of a meta's name", HTML: "<meta name=parsely-title content=" + name + ">" + heads},
		Page{Name: "a long h1", HTML: "<h1>" + name + "</h1>" + heads},
		Page{Name: "a long h1 with elements", HTML: "<h1><b>" + name + "</b></h1>" + heads},
		Page{Name: "a long title and h1 in noscripts", HTML: "<title>" + name + "</title><h1>a</h1><h2>b</h2>" + strings.Repeat("<noscript><h1><img src=x></h1></noscript>", 100)},
		Page{Name: "a long text in nested headings", HTML: "<h1>a</h1>" + strings.Repeat("<h2><div>", 10) + name},
		Page{Name: "a long title and headings", HTML: "<title>" + name + "</title>" + heads},
	)
}

// Numbered is unit once for each i in 0..n-1, %d being i.
func Numbered(unit string, n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, unit, i)
	}
	return b.String()
}
