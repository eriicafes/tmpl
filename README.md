# Go Tmpl

### Simple and powerful go templates with zero code generation.

Tmpl makes go templates composable, easy to work with and predictable, suitable for rendering pages with layouts or rendering page partials with frameworks like [htmx.org](https://htmx.org).

Tmpl organizes the way load [go templates](https://pkg.go.dev/html/template) and provides some essential template funcs and patterns.

Tmpl provides first-party support for [Vite](https://vite.dev).
See [Vite integration](vite/README.md) section.

Tmpl also implements the server side of [Inertia.js](https://inertiajs.com).
See [Inertia integration](inertia/README.md) section.

## Installation

```sh
go get github.com/eriicafes/tmpl
```

## Features

- Render templates with structs
- Automatic templates loading
- Supports template [layouts](#layouts)
- Pure [go templates](https://pkg.go.dev/html/template) (zero dependencies, zero code generation)
- [HTML streaming](html-streaming.md) support
- First-party [Vite integration](vite/README.md)
- First-party [Inertia integration](inertia/README.md)

## Setup

### Initialize templates.

```go
fs := os.DirFS("templates")

tp, err := tmpl.New(fs).Parse()

// or

tp := tmpl.New(fs).MustParse()
```

### Configure templates (optional)

```go
fs := os.DirFS("templates")
tp := tmpl.New(fs).
    SetExt("tmpl"). // default is "html"
    SetLayoutFilename("_layout"). // default is "layout"
    Funcs(funcMaps...). // register template funcs here
    OnLoad(func(name string, t *template.Template) {
        // called on template load, before template is parsed
        t.Funcs(template.FuncMap{})
    }).
    MustParse()
```

## Load templates

### Load individual templates.

The template is named after the last file and the other files will be associated templates.

```go
fs := os.DirFS("templates")
tp := tmpl.New(fs).
    Load("partials/header", "partials/footer", "pages/index").
    MustParse()

// in the above example, the loaded template is named "pages/index"
// however "partials/header" and "partials/footer" are associated templates available within "pages/index"
```

### Load directory (recommended).

Load all templates like in a file-based router. By default the layout filename for each path segment is `layout`.
Layouts templates are available as associated templates within the loaded template.

```go
fs := os.DirFS("templates")
tp := tmpl.New(fs).
    LoadTree("pages").
    MustParse()
```

## Autoload templates

Autoloaded templates are available as [associated templates](#render-associated-templates) in all templates.

```go
fs := os.DirFS("templates")
tp := tmpl.New(fs).
    Autoload("components").
    MustParse()
```

## Render templates

A template is any type that implements `tmpl.Template`.
Add a Tmpl method on your custom type and return a template definition.

> Tmpl has a default sync renderer and a stream renderer. [See streaming guide](html-streaming.md).

### Render template inline

```go
func main() {
    fs := os.DirFS("templates")
    tp := tmpl.New(fs).LoadTree("pages").MustParse()

    err := tp.Render(os.Stdout, tmpl.Tmpl("pages/home", tmpl.Map{
        "Title": "Homepage",
    }))
}
```

### Render template with types (recommended)

Implement the `tmpl.Template` interface for your custom type and use it to render.

```go
type Home struct {
    Title string
}

func (h Home) Tmpl() tmpl.Template {
    return tmpl.Tmpl("pages/home", h)
}

func main() {
    fs := os.DirFS("templates")
    tp := tmpl.New(fs).LoadTree("pages").MustParse()

    err := tp.Render(os.Stdout, Home{"Homepage"})
}
```

## Render associated templates

Associated templates are named templates within a template.
This is useful for rendering layouts, autoloaded templates or partials defined within the template.
Take a look at the example below:

```html
<!-- templates/pages/index.html -->
<main>
    <p>Button example</p>
    {{ template "button" .Message }}
</main>

{{ define "button" }}
<button>{{ . }}</button>
{{ end }}
```

```go
// main.go

type Index struct { 
    Message string
}

func (i Index) Tmpl() tmpl.Template {
    return tmpl.Tmpl("pages/index", i)
}

type Button struct {
    Text string
}

func (b Button) Tmpl() tmpl.Template {
    return tmpl.Associated("pages/index", "button", b.Text)
}

func main() {
    fs := os.DirFS("templates")
    tp := tmpl.New(fs).LoadTree("pages").MustParse()

    tp.Render(os.Stdout, Index{"Click me"})
    // outputs:
    // <main>
    //      <p>Button example</p>
    //      <button>Click me</button>
    // </main>

    tp.Render(os.Stdout, IndexButton{"Click me"})
    // outputs:
    // <button>Click me</button>

    // Or inline
    tp.Render(os.Stdout, tmpl.Associated("pages/index", "button", "Press me"))
    // outputs:
    // <button>Press me</button>
}
```

## Layouts

When using [LoadTree](#load-directory-recommended) layout templates for each path segment are available as associated templates.
Templates declare their layouts with `tmpl.Wrap`, while layout templates use `{{ children }}` to render their child content.
See the example below:

### Directory structure

```text
/
├── templates/
│   ├── components/
│   ├── pages/
│   │   │── index.html
│   │   └── layout.html
```

### HTML structure

```html
<!-- templates/pages/layout.html -->
<!DOCTYPE html>
<html lang="en">
  <head>
    <title>{{ .Title }}</title>
  </head>
  <body>
    <header>
      <h1>{{ .Title }}</h1>
    </header>
    {{ children }}
  </body>
</html>
```

```html
<!-- templates/pages/index.html -->
<main>
  <p>Hello {{ .Username }}</p>
</main>
```

### Go structure

```go
// main.go

type Layout struct {
    Title string
}

func (l Layout) Tmpl() tmpl.Template {
    return tmpl.Tmpl("pages/layout", l)
}

type Index struct {
    Title string
    Username string
}

func (i Index) Tmpl() tmpl.Template {
    return tmpl.Wrap(
        Layout{Title: i.Title},
        tmpl.Tmpl("pages/index", i),
    )
}

func main() {
    fs := os.DirFS("templates")
    tp := tmpl.New(fs).LoadTree("pages").MustParse()

    err := tp.Render(os.Stdout, Index{
        Title: "Homepage",
        Username: "Bob",
    })
}
```

A layout can have its own layout. A page only names its direct layout:

```go
func (l ProfileLayout) Tmpl() tmpl.Template {
    return tmpl.Wrap(Layout{Title: l.Title}, tmpl.Tmpl("pages/profile/layout", l))
}

func (p ProfilePage) Tmpl() tmpl.Template {
    return tmpl.Wrap(ProfileLayout{Title: "Profile"}, tmpl.Tmpl("pages/profile/index", p))
}
```

## Funcs

Tmpl predefines some template functions.

### map and props
Returns a map from successive arguments. Arguments length must be even.
```html
{{ $data := map "key" "value" }}
<div>
    <h1>{{ index $data "key" }}</h1>
</div>

<!-- or use as props when calling another template -->
{{ define "button" }}
<button type="{{ .type }}">{{ .text }}</button>
{{ end }}

{{ template "button" map "text" "Click me!" "type" "submit" }}
```

`props` is an alias for `map`, intended for component calls:

```html
{{ template "button" props "text" "Click me!" "type" "submit" }}
```

### clsx
Composes HTML class from successive arguments.
```html
{{ $class := clsx "flex gap-1 border p-3 rounded-lg"
    (eq .variant "error") "bg-red-100 text-red-500"
    (eq .variant "success") "bg-teal-100 text-teal-600"
    .class
}}
<div class="{{ $class }}">...</div>
```

### json
Encodes a value as JSON. The output is safe inside a script element.
```html
<script type="application/json">{{ json .Data }}</script>
<div data-config="{{ json .Config }}"></div>
```

### attrs
Renders HTML attributes from successive arguments. A `true` value renders the
attribute name alone, and `false` or `nil` omits it. String literals are trusted
like the rest of the template, and other values are escaped for their attribute.

```html
<button {{ attrs "type" "submit" "disabled" .disabled }}>Save</button>
```

Use `attrs` to pass any attributes to a component.

```html
<!-- button.html -->
<button {{ .attrs }}>
    {{ .text }}
</button>

<!-- index.html -->
{{ template "button" props
    "text" "Save"
    "attrs" (attrs "class" "w-full" "data-on:click" "@post('/posts')")
}}
```

To merge attributes, pass the result of `attrs` in place of a name and value.
Attributes render in the order given.

```html
<!-- button.html -->
<button {{ attrs "type" "button" .attrs }}>
    {{ .text }}
</button>

<!-- renders -->
<button type="button" class="w-full" data-on:click="@post(&#39;/posts&#39;)">
    Save
</button>
```

### tmpl & render
Go Templates does not have a clear way to render component content, so you
otherwise have to rely on overriding associated template definitions, which has
several pitfalls.

Use `tmpl` to create a `tmpl.Template` inside templates.

`tmpl [template name] [template data]`

Use `render` to execute component content. Component content can be a `tmpl.Template`, a string, or a [`streamtmpl`](#streamtmpl).

`render [component content]`

```html
<!-- button.html -->
<button class="{{ .class }}">
    {{ render .children }}
</button>

<!-- select.html -->
<select name="{{ .name }}">
    {{ render .children }}
</select>

<!-- index.html -->
<html>
    <head>...</head>
    <body>
        <form>
            <input name="message" type="text" placeholder="Your message" />

            {{ template "select" map
                "name" "subject"
                "children" (tmpl "subject-options" .Options) // template component
            }}
            {{ define "subject-options" }}
                {{ range . }}
                <option>{{ . }}</option>
                {{ end }}
            {{ end }}

            {{ template "button" map
                "class" "px-4 py-2 rounded-md bg-black text-white"
                "children" "Submit form" // string component
            }}
        </form>
    </body>
</html>
```

### children

Use `children` in a layout template to render its wrapped child.

```html
<!-- layout.html -->
<main>
    {{ children }}
</main>
```

### stream
Streams in templates that depend on an async value.
Streamed templates may optionally define pending and error templates as seen below.
See more about [HTML Streaming](html-streaming.md).
```html
<div>
    {{ stream "lazy" .LazyData }}
</div>

{{ define "lazy" }}
<p>Resolved: {{ . }}</p>
{{ end }}

<!-- pending template is optional -->
{{ define "lazy:pending" }}
<p>Loading...</p>
{{ end }}

<!-- error template is optional -->
{{ define "lazy:error" }}
<p>Failed: {{ . }}</p>
{{ end }}
```

### streamtmpl
`streamtmpl` is `stream` as a template value, so a streamed template can be passed as a prop and rendered with `render` where the component puts it.
It uses the same pending and error templates as `stream`.
```html
{{ template "card" props "children" (streamtmpl "lazy" .LazyData) }}
```

### await & tryawait
`await` blocks until an async value resolves and returns its data, failing the render when the value fails.
`tryawait` blocks the same way but returns a result with `Ok`, `Data` and `Err` instead of failing.
Both flush what has rendered so far before waiting.
To wait for an async value in Go, use `tmpl.Await(ctx, value)`, or `tmpl.TryAwait(ctx, value)` to get a typed result.
```html
{{ template "card" props "children" (tmpl "lazy" (await .LazyData)) }}

{{ with tryawait .LazyData }}
    {{ if .Ok }}<p>Resolved: {{ .Data }}</p>{{ else }}<p>Failed: {{ .Err }}</p>{{ end }}
{{ end }}
```

## Clone templates

Clone templates to share similar configurations between templates.

```go
fs := os.DirFS("templates")
tp1 := tmpl.New(fs).SetExt("tmpl")
// tmpl extension applies to tp1, tp2 and tp3

tp2, err := tp1.Clone()
tp2.Autoload("components/ui")
// components/ui autoload applies only to tp2

// MustClone panics on clone error
tp3 := tp1.MustClone().Autoload("components/icons")
// components/icons autoload applies only to tp3
```
