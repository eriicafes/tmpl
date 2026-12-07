package inertiatest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/eriicafes/tmpl"
	"github.com/eriicafes/tmpl/inertia"
)

// recorder records the errors reported through it instead of failing the test.
type recorder struct {
	testing.TB
	errors []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}

var templates = tmpl.New(fstest.MapFS{
	"app.html": {Data: []byte(`<html><body>{{ .Body }}</body></html>`)},
}).Load("app").MustParse()

// newApp returns a handler with routes that exercise the client.
func newApp() http.Handler {
	in := inertia.New(inertia.Config{
		Templates: templates,
		Version:   func(*http.Request) string { return "v1" },
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) {
		inertia.Flash(r, "toast", "hi")
		err := inertia.Render(w, r, inertia.Comp("Users/Show", inertia.Props{
			"user":  map[string]any{"name": "taylor", "roles": []string{"admin"}},
			"posts": inertia.Defer(func(context.Context) ([]int, error) { return []int{1}, nil }),
			"stats": inertia.Defer(func(context.Context) (int, error) { return 7, nil }, "sidebar"),
		}))
		if err != nil {
			inertia.HandleError(w, r, err)
		}
	})
	mux.HandleFunc("POST /echo", func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var body map[string]any
		json.Unmarshal(b, &body)
		inertia.Render(w, r, inertia.Comp("Echo", inertia.Props{
			"body":        body,
			"contentType": r.Header.Get("Content-Type"),
		}))
	})
	mux.HandleFunc("GET /cookie", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("session"); err == nil {
			inertia.Render(w, r, inertia.Comp("Cookie", inertia.Props{"session": c.Value}))
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "abc", Path: "/"})
		http.Redirect(w, r, "/cookie", http.StatusFound)
	})
	return in.Middleware(mux)
}

func TestLookup(t *testing.T) {
	m := map[string]any{
		"user":  map[string]any{"name": "taylor"},
		"posts": []any{map[string]any{"id": 1.0}},
		"empty": nil,
	}
	tests := []struct {
		path  string
		value any
		ok    bool
	}{
		{"user.name", "taylor", true},
		{"posts.0.id", 1.0, true},
		{"empty", nil, true},
		{"user.age", nil, false},
		{"posts.1", nil, false},
		{"posts.-1", nil, false},
		{"posts.x", nil, false},
		{"user.name.first", nil, false},
		{"missing", nil, false},
	}
	for _, test := range tests {
		value, ok := Lookup(m, test.path)
		if value != test.value || ok != test.ok {
			t.Errorf("%s expected: (%v, %v), got: (%v, %v)", test.path, test.value, test.ok, value, ok)
		}
	}
}

func TestAssertions(t *testing.T) {
	tests := []struct {
		name   string
		assert func(r *Response)
		// errors is the expected number of reported errors.
		errors int
	}{
		{"status", func(r *Response) { r.AssertStatus(http.StatusOK) }, 0},
		{"wrong status", func(r *Response) { r.AssertStatus(http.StatusNotFound) }, 1},
		{"component", func(r *Response) { r.AssertInertia("Users/Show") }, 0},
		{"wrong component", func(r *Response) { r.AssertInertia("Users/Edit") }, 1},
		{"prop", func(r *Response) { r.AssertProp("user.name", "taylor") }, 0},
		{"prop compared as JSON", func(r *Response) { r.AssertProp("user.roles", []string{"admin"}) }, 0},
		{"wrong prop", func(r *Response) { r.AssertProp("user.name", "otwell") }, 1},
		{"missing prop", func(r *Response) { r.AssertProp("user.age", 30) }, 1},
		{"prop missing", func(r *Response) { r.AssertPropMissing("posts") }, 0},
		{"prop not missing", func(r *Response) { r.AssertPropMissing("user") }, 1},
		{"deferred", func(r *Response) { r.AssertDeferred("posts", "stats") }, 0},
		{"not deferred", func(r *Response) { r.AssertDeferred("user", "posts", "other") }, 2},
		{"flash", func(r *Response) { r.AssertFlash("toast", "hi") }, 0},
		{"wrong flash", func(r *Response) { r.AssertFlash("toast", "bye") }, 1},
		{"missing flash", func(r *Response) { r.AssertFlash("notice", "hi") }, 1},
		{"page field", func(r *Response) { r.AssertPage("deferredProps.sidebar", []string{"stats"}) }, 0},
		{"wrong page field", func(r *Response) { r.AssertPage("version", "v2") }, 1},
		{"missing page field", func(r *Response) { r.AssertPage("clearHistory", true) }, 1},
		{"not a redirect", func(r *Response) { r.AssertRedirect("/") }, 2},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rec := &recorder{TB: t}
			res := New(rec, newApp()).Get("/users/1")
			test.assert(res)
			if len(rec.errors) != test.errors {
				t.Errorf("errors expected: %d, got: %d %q", test.errors, len(rec.errors), rec.errors)
			}
		})
	}
}

func TestPageSources(t *testing.T) {
	tests := []struct {
		name string
		do   func(c *Client) *Response
	}{
		{"full page load", func(c *Client) *Response { return c.Get("/users/1") }},
		{"inertia visit", func(c *Client) *Response {
			c.Version = "v1"
			return c.Visit("/users/1")
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := New(t, newApp())
			page := test.do(c).AssertStatus(http.StatusOK).Page()
			if page.Component != "Users/Show" || page.URL != "/users/1" {
				t.Errorf("expected: Users/Show at /users/1, got: %s at %s", page.Component, page.URL)
			}
			if c.Version != "v1" {
				t.Errorf("version expected: %q, got: %q", "v1", c.Version)
			}
			if got := Prop[string](test.do(c), "user.name"); got != "taylor" {
				t.Errorf("prop expected: %q, got: %q", "taylor", got)
			}
		})
	}
}

func TestReloads(t *testing.T) {
	c := New(t, newApp())
	page := c.Get("/users/1")
	tests := []struct {
		name   string
		reload func() *Response
		props  []string
	}{
		{"reload", page.Reload, []string{"user"}},
		{"only", func() *Response { return page.ReloadOnly("posts") }, []string{"posts"}},
		{"except", func() *Response { return page.ReloadExcept("user") }, []string{"posts", "stats"}},
		{"deferred props", page.LoadDeferredProps, []string{"posts", "stats"}},
		{"deferred groups", func() *Response { return page.LoadDeferredGroups("sidebar") }, []string{"stats"}},
	}
	all := []string{"user", "posts", "stats"}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			res := test.reload().AssertStatus(http.StatusOK)
			for _, p := range all {
				_, got := Lookup(res.Page().Props, p)
				want := false
				for _, q := range test.props {
					want = want || p == q
				}
				if got != want {
					t.Errorf("%s present expected: %v, got: %v", p, want, got)
				}
			}
		})
	}
}

func TestRequests(t *testing.T) {
	c := New(t, newApp())
	c.Header.Set("X-Custom", "1")
	req := c.InertiaRequest(http.MethodPost, "/echo", map[string]any{"title": "hi"})
	headers := map[string]string{
		"X-Inertia":        "true",
		"X-Requested-With": "XMLHttpRequest",
		"Content-Type":     "application/json",
	}
	for k, want := range headers {
		if got := req.Header.Get(k); got != want {
			t.Errorf("%s expected: %q, got: %q", k, want, got)
		}
	}

	res := c.Post("/echo", map[string]any{"title": "hi"}).
		AssertProp("body", map[string]any{"title": "hi"}).
		AssertProp("contentType", "application/json")
	if got := res.Request.Header.Get("X-Custom"); got != "1" {
		t.Errorf("X-Custom expected: %q, got: %q", "1", got)
	}

	c.Get("/cookie").AssertRedirect("/cookie")
	c.Visit("/cookie").AssertProp("session", "abc")
}

func TestFlash(t *testing.T) {
	res := New(t, newApp()).Get("/users/1")
	if got := Flash[string](res, "toast"); got != "hi" {
		t.Errorf("flash expected: %q, got: %q", "hi", got)
	}
	if got := Prop[[]string](res, "user.roles"); strings.Join(got, ",") != "admin" {
		t.Errorf("prop expected: %v, got: %v", []string{"admin"}, got)
	}
}
