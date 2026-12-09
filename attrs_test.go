package tmpl

import (
	"html/template"
	"io"
	"strings"
	"testing"
	"testing/fstest"
)

type flag bool

var yes = true

func TestAttrs(t *testing.T) {
	tests := []struct {
		name   string
		text   string
		data   any
		output string
		err    string
	}{
		{
			name:   "pairs in order",
			text:   `<button {{ attrs "type" "submit" "disabled" true "hidden" false "title" nil }}>`,
			output: `<button type="submit" disabled>`,
		},
		{
			name:   "escapes values",
			text:   `<p {{ attrs "title" .title }}>`,
			data:   map[string]any{"title": `a"b<c>`},
			output: `<p title="a&#34;b&lt;c&gt;">`,
		},
		{
			name:   "filters unsafe urls",
			text:   `<a {{ attrs "href" .href "src" .src }}>`,
			data:   map[string]any{"href": "javascript:alert(1)", "src": "/img.png"},
			output: `<a href="#ZgotmplZ" src="/img.png">`,
		},
		{
			name:   "escapes event handlers as javascript",
			text:   `<p {{ attrs "onclick" .onclick }}>`,
			data:   map[string]any{"onclick": "alert(1)"},
			output: `<p onclick="&#34;alert(1)&#34;">`,
		},
		{
			name:   "framework attributes",
			text:   `<p {{ attrs ":class" .class "@click" .click "x-on:keyup.enter" .keyup }}>`,
			data:   map[string]any{"click": "open = true", "class": "cls", "keyup": "go()"},
			output: `<p :class="cls" @click="open = true" x-on:keyup.enter="go()">`,
		},
		{
			name: "invalid name",
			text: `<p {{ attrs .name "1" }}>`,
			data: map[string]any{"name": `x" onload="alert(1)`},
			err:  `invalid attribute name "x\" onload=\"alert(1)"`,
		},
		{
			name:   "merges html attributes",
			text:   `<p {{ attrs "id" "a" .attrs "class" "b" }}>`,
			data:   map[string]any{"attrs": template.HTMLAttr(`data-x="1"`)},
			output: `<p id="a" data-x="1" class="b">`,
		},
		{
			name:   "merges consecutive html attributes",
			text:   `<p {{ attrs .a .b "id" "x" .empty }}>`,
			data:   map[string]any{"a": template.HTMLAttr(`class="a"`), "b": template.HTMLAttr(`data-b="1"`), "empty": template.HTMLAttr("")},
			output: `<p class="a" data-b="1" id="x">`,
		},
		{
			name:   "skips empty html attributes",
			text:   `<p {{ attrs .empty .empty }}>`,
			data:   map[string]any{"empty": template.HTMLAttr("")},
			output: `<p >`,
		},
		{
			name:   "skips nil attributes",
			text:   `<button {{ attrs "type" "button" .attrs }}>`,
			data:   map[string]any{},
			output: `<button type="button">`,
		},
		{
			name:   "toggles named and pointer bools",
			text:   `<p {{ attrs "hidden" .off "open" .on "inert" .offPtr "checked" .onPtr "required" .nilPtr }}>`,
			data:   map[string]any{"off": flag(false), "on": flag(true), "offPtr": new(bool), "onPtr": &yes, "nilPtr": (*bool)(nil)},
			output: `<p open checked>`,
		},
		{
			name: "html attributes as value",
			text: `<p {{ attrs "id" .a }}>`,
			data: map[string]any{"a": template.HTMLAttr(`class="a"`)},
			err:  "expected value for key id found template.HTMLAttr",
		},
		{
			name: "missing value",
			text: `<p {{ attrs "id" "a" "class" }}>`,
			err:  "key class missing value",
		},
		{
			name: "non-string name",
			text: `<p {{ attrs 1 "a" }}>`,
			err:  "expected string key found int",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			templates := New(fstest.MapFS{
				"page.html": {Data: []byte(test.text)},
			}).Load("page").MustParse()
			var b strings.Builder
			err := templates.Render(&b, Tmpl("page", test.data))
			switch {
			case test.err != "" && (err == nil || !strings.Contains(err.Error(), test.err)):
				t.Errorf("expected err: %q got: %v", test.err, err)
			case test.err == "" && err != nil:
				t.Errorf("expected err: nil got: %v", err)
			case test.err == "" && b.String() != test.output:
				t.Errorf("expected: %s got: %s", test.output, b.String())
			}
		})
	}
}

func TestAttrsLiterals(t *testing.T) {
	fsys := fstest.MapFS{
		"ui/button.html": {Data: []byte(`<button type="button" {{ .attrs }}>{{ .text }}</button>`)},
		"ui/link.html":   {Data: []byte(`<a {{ attrs "href" .href "data-on:click" .click }}>{{ .text }}</a>`)},
		"ui/dialog.html": {Data: []byte(`<dialog>{{ template "ui/button" props "text" "Close" "attrs" (attrs "class" "close" .attrs) }}</dialog>`)},
		"pages/literal.html": {Data: []byte(
			`{{ template "ui/button" props "text" "Save" "attrs" (attrs "class" "w-full" "data-on:click" "@post('/posts')" "onclick" ` + "`go(\"x\")`" + `) }}`,
		)},
		"pages/data.html": {Data: []byte(
			`{{ template "ui/button" props "text" "Save" "attrs" (attrs "data-on:click" .click "href" .href) }}`,
		)},
		"pages/variable.html": {Data: []byte(
			`{{ $click := "@post('/posts')" }}<p {{ attrs "data-on:click" $click }}><p {{ "@get('/x')" | attrs "data-on:click" }}>`,
		)},
		"pages/props.html": {Data: []byte(
			`{{ template "ui/link" props "text" "Open" "href" "/posts" "click" "@get('/posts')" }}` +
				`{{ template "ui/link" props "text" "Open" "href" .href "click" .click }}`,
		)},
		"pages/nested.html": {Data: []byte(
			`{{ if true }}{{ range .items }}{{ with . }}<p {{ attrs "data-on:click" "@get('/x')" }}>{{ end }}{{ end }}{{ end }}` +
				`{{ define "block" }}<p {{ attrs "onclick" "go()" }}>{{ end }}{{ template "block" }}`,
		)},
		"pages/through.html": {Data: []byte(
			`{{ template "ui/dialog" props "attrs" (attrs "data-on:click" "@post('/close')") }}`,
		)},
		"pages/derived.html": {Data: []byte(
			`<p {{ attrs "data-on:click" (printf "%s" "@post('/x')") }}>`,
		)},
	}
	templates := New(fsys).OnLoad(func(name string, t *template.Template) {
		template.Must(t.New("onload").Parse(`<p {{ attrs "data-on:click" "@get('/onload')" }}>`))
	}).Autoload("ui").Load("pages/literal").Load("pages/data").Load("pages/variable").
		Load("pages/props").Load("pages/nested").Load("pages/through").Load("pages/derived").MustParse()
	data := map[string]any{"click": "@post('/posts')", "href": "javascript:alert(1)", "items": []int{1}}

	tests := []struct {
		name   string
		output string
	}{
		{
			name:   "pages/literal",
			output: `<button type="button" class="w-full" data-on:click="@post(&#39;/posts&#39;)" onclick="go(&#34;x&#34;)">Save</button>`,
		},
		{
			name:   "pages/data",
			output: `<button type="button" data-on:click="&#34;@post(&#39;/posts&#39;)&#34;" href="#ZgotmplZ">Save</button>`,
		},
		{
			name:   "pages/variable",
			output: `<p data-on:click="@post(&#39;/posts&#39;)"><p data-on:click="@get(&#39;/x&#39;)">`,
		},
		{
			name: "pages/props",
			output: `<a href="/posts" data-on:click="@get(&#39;/posts&#39;)">Open</a>` +
				`<a href="#ZgotmplZ" data-on:click="&#34;@post(&#39;/posts&#39;)&#34;">Open</a>`,
		},
		{
			name:   "pages/nested",
			output: `<p data-on:click="@get(&#39;/x&#39;)"><p onclick="go()">`,
		},
		{
			name:   "pages/through",
			output: `<dialog><button type="button" class="close" data-on:click="@post(&#39;/close&#39;)">Close</button></dialog>`,
		},
		{
			name:   "pages/derived",
			output: `<p data-on:click="&#34;@post(&#39;/x&#39;)&#34;">`,
		},
	}
	t.Run("parsed in OnLoad", func(t *testing.T) {
		var b strings.Builder
		if err := templates.Render(&b, Associated("pages/literal", "onload", nil)); err != nil {
			t.Fatal(err)
		}
		if expected := `<p data-on:click="@get(&#39;/onload&#39;)">`; b.String() != expected {
			t.Errorf("expected: %s got: %s", expected, b.String())
		}
	})
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var b strings.Builder
			if err := templates.Render(&b, Tmpl(test.name, data)); err != nil {
				t.Fatal(err)
			}
			if b.String() != test.output {
				t.Errorf("expected: %s got: %s", test.output, b.String())
			}
		})
	}
}

func TestAttrSetLazySharedAndCached(t *testing.T) {
	templates := New(fstest.MapFS{
		"page.html": {Data: []byte(`<a {{ attrs "href" .href }}>`)},
	}).Load("page").MustParse()
	parsed := templates.parsed["page"]
	if err := templates.Render(io.Discard, Tmpl("page", map[string]any{"href": nil})); err != nil {
		t.Fatal(err)
	}
	if templates.attrSet(parsed).literals != nil {
		t.Error("expected literals not to be collected before attrs needs them")
	}
	for range 2 {
		if err := templates.Render(io.Discard, Tmpl("page", map[string]any{"href": "/x"})); err != nil {
			t.Fatal(err)
		}
	}
	set := templates.attrSet(parsed)
	if set != templates.attrSet(parsed) {
		t.Error("expected one attrSet per template set")
	}
	if _, ok := set.templates.Load("href"); !ok {
		t.Error("expected the template for a literal name to be cached")
	}

	// Names that are not literals are not cached.
	if _, err := set.attrs("data-"+strings.Repeat("x", 3), "1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := set.templates.Load("data-xxx"); ok {
		t.Error("expected the template for a non-literal name not to be cached")
	}
}

func BenchmarkAttrs(b *testing.B) {
	templates := New(fstest.MapFS{
		"page.html": {Data: []byte(`{{ range .items }}<a {{ attrs "href" .href "title" .title "class" .class }}>x</a>{{ end }}`)},
	}).Load("page").MustParse()
	items := make([]map[string]any, 100)
	for i := range items {
		items[i] = map[string]any{"href": "/x", "title": "t", "class": "c"}
	}
	for b.Loop() {
		templates.Render(io.Discard, Tmpl("page", map[string]any{"items": items}))
	}
}
