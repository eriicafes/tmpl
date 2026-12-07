## Inertia Integration

[Inertia](https://inertiajs.com) lets you build a React, Vue or Svelte single-page application with ordinary server routes and handlers. Each handler renders a page component with the props it needs, and there is no separate JSON API.

The `inertia` package implements the server side of the Inertia v3 protocol for `net/http`, and renders the root view with tmpl. See [examples/inertia](../examples/inertia) for a complete React application.

### Setup

#### 1. Create the root view.

The root view is the HTML document a browser receives on its first visit. `{{ .Body }}` holds the page data and the element the page mounts in.

```html
<!-- app/app.html -->
<!DOCTYPE html>
<html lang="en">
<head>
    <meta charset="UTF-8">
    {{ vite_react_refresh }}
    {{ vite "app/app.tsx" (print "app/pages/" .Component ".tsx") }}
    {{ .Head }}
</head>
<body>
    {{ .Body }}
</body>
</html>
```

The root view's data is an `inertia.Root`:

| Field | What it holds |
| --- | --- |
| `.Body` | The page data script and the root element. |
| `.Head` | Head tags returned by [server-side rendering](#server-side-rendering). |
| `.Component` | The page component's name, such as `Users/Show`. |
| `.Props`, `.URL`, `.Version` | The page's props, URL and asset version. |
| `.Data` | Values passed with `inertia.ViewData`. |

#### 2. Create the Inertia instance and add the middleware.

```go
v, _ := vite.New(vite.Config{Dev: *dev})
templates := tmpl.New(os.DirFS("app")).Funcs(v.Funcs()).Load("app").MustParse()

in := inertia.New(inertia.Config{
    Templates: templates,
    Version:   func(*http.Request) string { return v.Version() },
    ErrorPage: "Error",
    Share: func(r *http.Request) (inertia.Props, error) {
        return inertia.Props{"appName": "My App"}, nil
    },
})

mux := http.NewServeMux()
// register routes...
http.ListenAndServe(":8000", in.Middleware(mux))
```

Every `Config` field except `Templates` is optional, and `New` panics without it:

| Field | Purpose |
| --- | --- |
| `RootView` | Returns the root view template. Defaults to `tmpl.Tmpl("app", root)`. |
| `RootID` | The id the page mounts in. Defaults to `"app"`. |
| `Version` | The [asset version](#asset-versioning). |
| `Share` | [Shared props](#shared-data) for every page. |
| `ErrorPage` | The component [errors](#errors) render with. |
| `EncryptHistory` | [Encrypts history](#history-encryption) for every page. |
| `PreserveBigIntegers` | Sends [large integers](#large-integers) as `BigInt`. |
| `Flash` | Stores [flash data and validation errors](#flash-data) across redirects. |
| `SSR` | Enables [server-side rendering](#server-side-rendering). |
| `JSONMarshal` | Encodes pages, props and JSON errors. Defaults to `json.Marshal`. |
| `ReportError` | Reports errors that do not fail the request. Errors are discarded when it is nil. |

#### 3. Create the client.

```tsx
// app/app.tsx
import "vite/modulepreload-polyfill"
import { createInertiaApp } from "@inertiajs/react"
import { createRoot } from "react-dom/client"

createInertiaApp({
  resolve: (name) => {
    const pages = import.meta.glob("./pages/**/*.tsx")
    return pages[`./pages/${name}.tsx`]()
  },
  setup({ el, App, props }) {
    createRoot(el).render(<App {...props} />)
  },
})
```

### Rendering pages

A page is any type that implements `inertia.Component`, like `tmpl.Template` for templates.
Add a Component method on your custom type and return a component definition made with `inertia.Comp`.

#### Render page inline

Pass `inertia.Comp` a component name and its props:

```go
mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) {
    user, err := findUser(r.Context(), r.PathValue("id"))
    if err != nil {
        inertia.HandleError(w, r, err)
        return
    }
    err = inertia.Render(w, r, inertia.Comp("Users/Show", inertia.Props{"user": user}))
    if err != nil {
        inertia.HandleError(w, r, err)
    }
})
```

`Render` writes nothing when it fails, so its error can be passed to `HandleError`. Use `RenderStatus` to render with another status code.

A page that needs no handler logic can be registered with `inertia.Handler`:

```go
mux.Handle("GET /about", inertia.Handler(inertia.Comp("About", nil)))
```

#### Render page with types (recommended)

Implement the `inertia.Component` interface for your custom type and use it to render. Define a struct with `json` tags for props checked at compile time. Fields may hold plain values or `inertia.Prop[T]` wrappers, and nested structs may hold `Prop` fields too: a `Defer` in `Auth.Posts` below is deferred as `auth.posts`.

```go
type ShowUserPage struct {
    User  User                 `json:"user"`
    Posts inertia.Prop[[]Post] `json:"posts"`
    Auth  struct {
        Can inertia.Prop[[]string] `json:"can"`
    } `json:"auth"`
}

func (p ShowUserPage) Component() inertia.Component {
    return inertia.Comp("Users/Show", p)
}

page := ShowUserPage{User: user, Posts: inertia.Defer(postsQuery)}
page.Auth.Can = inertia.Lazy(permissions)
inertia.Render(w, r, page)
```

A `Prop` is resolved only as a prop or a struct field. Inside a slice or a nested `Props` map it fails to encode. The zero `Prop` is sent as `null`. `inertia.Info` returns a component's name and props.

#### Props

`inertia.Props` maps prop names to values that encode to JSON. Keys with dots set nested props, so `"auth.permissions"` becomes `permissions` inside `auth`. A prop you leave out is omitted, while a nil value is sent as `null`.

`Comp` also accepts any map with string keys, or a struct whose exported fields become props, named by their `json` tags, as in [Render page with types](#render-page-with-types-recommended).

### Prop types

Each constructor returns an `inertia.Prop[T]`, where `T` is the type the client receives. A prop function has the form `func(context.Context) (T, error)`. Prop functions run after the handler calls `Render`, concurrently with each other, and receive the request's context. A plain prop function in `Props` is lazy.

| Prop | Behavior |
| --- | --- |
| `inertia.Lazy(fn)` | Evaluated only when the response includes the prop. |
| `inertia.Optional(fn)` | Sent only when a partial reload requests it, such as with `<WhenVisible>`. |
| `inertia.Defer(fn, group...)` | Left out of the first response and fetched right after the page mounts. Props in the same group are fetched together. |
| `inertia.Value(value)` | A plain value, to chain methods on. A prop function is lazy, here and in `Always`, `Merge`, `DeepMerge` and `Once`. |
| `inertia.Always(value)` | Included in every response, even partial reloads that did not request it. |
| `inertia.Merge(value)` | Appended to the existing value on the client. |
| `inertia.DeepMerge(value)` | Merged at every depth on the client. |
| `inertia.Once(value)` | Resolved once and cached by the client. |
| `inertia.Scroll(fn)` | A page of items for `<InfiniteScroll>`. The function returns the items and an `inertia.ScrollMeta`. |

Chain methods to combine behaviors. Each method returns a copy, so the original prop is unchanged:

| Method | Behavior |
| --- | --- |
| `.Merge()`, `.Prepend()`, `.DeepMerge()` | Merge new values after, before, or into existing ones. |
| `.AppendAt(path)` | Merge only the list at `path`, such as `"data"`. |
| `.MatchOn(keys...)` | Replace existing items whose key matches. |
| `.Always()` | Include a prop, such as a lazy one, in every response. |
| `.Rescue()` | Leave a failing prop out and report the error instead of failing the page. |
| `.Once()`, `.As(key)` | Cache the prop on the client, optionally under another key. |
| `.For(d)`, `.Until(t)` | Expire a cached prop after a duration or at a time. |
| `.Fresh(condition)` | Send a cached prop again when `condition` is true. |

```go
inertia.Render(w, r, inertia.Comp("Dashboard", inertia.Props{
    "user":     user,
    "posts":    inertia.Defer(posts, "posts").Rescue(),
    "comments": inertia.Optional(comments),
    "plans":    inertia.Once(plans).For(24 * time.Hour),
}))
```

### Shared data

`Config.Share` returns props shared with every page. It runs before your handler, so wrap values your handler may change in `inertia.Lazy`. A page's own prop replaces a shared prop of the same name, and dotted keys merge into shared objects.

To share a prop on a group of routes, call `inertia.Share` from middleware or a handler:

```go
func shareTeam(next http.Handler) http.Handler {
    return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        inertia.Share(r, "team", teamFromRequest(r))
        next.ServeHTTP(w, r)
    })
}
```

Use `inertia.ViewData(r, key, value)` to pass a value to the root view's `.Data` without sending it as a prop.

### Redirects

Redirect from handlers as usual. After a `PUT`, `PATCH` or `DELETE` request, the middleware turns `302` redirects into `303`, so the browser follows them with a `GET` request.

- `inertia.Back(w, r)` redirects to the previous page.
- `inertia.Location(w, r, url)` performs a full page visit, for external URLs such as a payment page.

`inertia.IsInertia(r)` reports whether a request is an Inertia visit, and `inertia.IsPrefetch(r)` whether it is a prefetch, which handlers can check to skip side effects.

### Flash data

Flash data and validation errors survive a redirect in `Config.Flash`. The `FlashStore` interface matches [httpx](https://github.com/eriicafes/httpx)'s `session.FlashCookie`, which stores them in a signed cookie:

```go
flash, err := session.NewFlashCookie[inertia.Flashed](session.DefaultCookieOptions("inertia_flash",
    session.WithCookieSecret(session.Secret(key)),
))

in := inertia.New(inertia.Config{
    Templates: templates,
    Flash:     flash,
})
```

Call `inertia.Flash` before redirecting or rendering. The page receives the value in its `flash` field rather than its props, so it does not reappear when the user navigates back. Prefetch requests leave flash data for the real visit.

```go
inertia.Flash(r, "toast", "Post created!")
http.Redirect(w, r, "/posts", http.StatusFound)
```

#### Validation errors

`inertia.Invalid` stores validation errors and redirects back, and the page receives them in its `errors` prop. Errors may hold one message or a list of messages per field. When the client names an error bag, the errors are nested under it.

```go
if title == "" {
    return inertia.Invalid(w, r, map[string]string{"title": "The title field is required."})
}
```

### Errors

`inertia.HandleError` responds to an error. It reads the status code, message and data from the error's `StatusCode`, `Message` and `ErrorData` methods, as httpx's `httperrors` provide, and defaults to `500`.

- An error with `"details"` from a non-`GET` request becomes [validation errors](#validation-errors).
- A request that expects JSON receives the error as JSON.
- With `Config.ErrorPage` set, the error page renders with an `error` prop holding the `status` and `message`. Server errors show their status text rather than their message.
- Otherwise the message is sent as plain text.

`HandleError` matches httpx's error handler signature, so httpx routes can return errors:

```go
mux := httpx.Fallback(http.NewServeMux(), inertia.HandleError)

mux.Route("POST /posts", func(w http.ResponseWriter, r *http.Request) error {
    if title == "" {
        return httperrors.New("Invalid input", http.StatusUnprocessableEntity, httperrors.Details{
            "title": "The title field is required.",
        })
    }
    // ...
})

// Render unmatched URLs with the error page.
mux.Route("/", func(w http.ResponseWriter, r *http.Request) error {
    return httperrors.New("Not Found", http.StatusNotFound)
})
```

### History encryption

Set `Config.EncryptHistory` to encrypt every page in the browser's history state, or call `inertia.EncryptHistory(r)` for single pages and `inertia.EncryptHistory(r, false)` to opt out. Call `inertia.ClearHistory(r)` when logging a user out, so the back button can no longer restore their pages. History encryption needs HTTPS or `localhost`.

### Large integers

JavaScript holds integers exactly only up to `9007199254740991`. Set `Config.PreserveBigIntegers`, or call `inertia.PreserveBigIntegers(r)` for a page, to send larger integers as `BigInt` values.

### Asset versioning

When the asset version changes, clients running old assets perform a full page reload on their next visit. `vite.Vite.Version` returns a hash of the Vite manifest, which changes with every build. Return any other value, such as a release's commit, from `Config.Version`.

### Server-side rendering

Set `Config.SSR` to render full page loads on the server. In production, build the SSR bundle with `@inertiajs/vite` and run it with node. In development, point it at the Vite dev server:

```go
ssr := &inertia.SSR{} // http://127.0.0.1:13714/render
if *dev {
    ssr.URL = v.DevOrigin + "/__inertia_ssr"
}
```

When rendering fails, the page falls back to client-side rendering and the error is reported with `Config.ReportError`.

### Testing pages

The `inertiatest` package sends requests to a handler and asserts the rendered page. Prop paths use dots, such as `user.name` or `users.0.name`, and expected values are compared by the JSON they encode to.

```go
func TestShowUser(t *testing.T) {
    client := inertiatest.New(t, app)

    page := client.Get("/users/1").
        AssertStatus(http.StatusOK).
        AssertInertia("Users/Show").
        AssertProp("user.name", "Taylor").
        AssertPropMissing("user.password").
        AssertDeferred("posts")

    page.LoadDeferredProps().AssertProp("posts.0.title", "Hello")
    page.ReloadOnly("comments").AssertProp("comments", []string{})

    link := inertiatest.Prop[string](page, "inviteLink")
    client.Get(link).AssertStatus(http.StatusOK)
}
```

| Method | Purpose |
| --- | --- |
| `Get`, `Visit`, `Post`, `Put`, `Patch`, `Delete`, `Do` | Full page loads, Inertia visits and other requests. Cookies are kept between requests. |
| `AssertStatus`, `AssertRedirect` | The response's status and redirect location. |
| `AssertInertia`, `AssertProp`, `AssertPropMissing` | The page's component and props. |
| `AssertDeferred`, `AssertFlash`, `AssertPage` | Deferred props, flash data and other page fields. |
| `Reload`, `ReloadOnly`, `ReloadExcept` | Reload the page, fully or partially. |
| `LoadDeferredProps`, `LoadDeferredGroups` | Fetch deferred props as the client does after mounting. |
| `inertiatest.Prop[T]`, `inertiatest.Flash[T]` | Decode a prop or flash value. |
