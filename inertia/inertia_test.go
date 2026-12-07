package inertia

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/eriicafes/tmpl"
)

// cookieFlash is an unsigned FlashStore for tests.
type cookieFlash struct{}

func (cookieFlash) Peek(r *http.Request) (Flashed, error) {
	var f Flashed
	c, err := r.Cookie("flash")
	if err != nil {
		return f, err
	}
	b, err := base64.URLEncoding.DecodeString(c.Value)
	if err != nil {
		return f, err
	}
	return f, json.Unmarshal(b, &f)
}

func (s cookieFlash) Get(w http.ResponseWriter, r *http.Request) (Flashed, error) {
	f, err := s.Peek(r)
	if err != nil {
		return f, err
	}
	http.SetCookie(w, &http.Cookie{Name: "flash", Path: "/", MaxAge: -1})
	return f, nil
}

func (cookieFlash) Set(w http.ResponseWriter, data Flashed, options ...func(*http.Cookie)) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: "flash", Path: "/", Value: base64.URLEncoding.EncodeToString(b)})
	return nil
}

type httpError struct {
	status  int
	message string
	data    map[string]any
}

func (e *httpError) Error() string             { return e.message }
func (e *httpError) StatusCode() int           { return e.status }
func (e *httpError) Message() string           { return e.message }
func (e *httpError) ErrorData() map[string]any { return e.data }

var templates = tmpl.New(fstest.MapFS{
	"app.html": {Data: []byte(`<html class="{{ .Data.theme }}"><head><title>{{ .Component }}</title>{{ .Head }}</head><body>{{ .Body }}</body></html>`)},
}).Load("app").MustParse()

// client sends requests to a handler and keeps cookies between them.
type client struct {
	t   *testing.T
	h   http.Handler
	jar http.CookieJar
}

var baseURL, _ = url.Parse("http://example.com")

func newClient(t *testing.T, h http.Handler) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, h: h, jar: jar}
}

func setup(t *testing.T, cfg Config, routes func(mux *http.ServeMux)) *client {
	t.Helper()
	cfg.Templates = templates
	if cfg.Flash == nil {
		cfg.Flash = cookieFlash{}
	}
	mux := http.NewServeMux()
	routes(mux)
	return newClient(t, New(cfg).Middleware(mux))
}

func handle(mux *http.ServeMux, pattern string, h func(w http.ResponseWriter, r *http.Request) error) {
	mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			HandleError(w, r, err)
		}
	})
}

// request returns a request with the given header key/value pairs.
func request(method, path string, header ...string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	return req
}

// visit returns an Inertia request with the given header key/value pairs.
func visit(method, path string, header ...string) *http.Request {
	return request(method, path, append([]string{"X-Inertia", "true"}, header...)...)
}

// partial returns an Inertia partial reload of component.
func partial(path, component, header, props string) *http.Request {
	return visit(http.MethodGet, path, "X-Inertia-Partial-Component", component, header, props)
}

func (c *client) do(req *http.Request) *httptest.ResponseRecorder {
	u := baseURL.ResolveReference(req.URL)
	for _, cookie := range c.jar.Cookies(u) {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	c.jar.SetCookies(u, rec.Result().Cookies())
	return rec
}

// absent is expected for page fields that must be missing.
var absent = struct{ absent bool }{true}

// step is a request and the response expected for it.
type step struct {
	name   string
	req    *http.Request
	status int
	// header holds expected response headers.
	header map[string]string
	// body is the expected response body, ignoring surrounding space.
	body string
	// fields holds expected page fields at dotted paths, such as "props.user.name".
	fields map[string]any
	// check runs after the response is checked.
	check func(t *testing.T)
}

// run sends each step's request in order, sharing cookies.
func (c *client) run(steps []step) {
	c.t.Helper()
	for _, s := range steps {
		c.t.Run(s.name, func(t *testing.T) {
			rec := c.do(s.req)
			if rec.Code != s.status {
				t.Errorf("status expected: %d, got: %d\n%s", s.status, rec.Code, rec.Body)
			}
			for _, k := range slices.Sorted(maps.Keys(s.header)) {
				if got := rec.Header().Get(k); got != s.header[k] {
					t.Errorf("header %s expected: %q, got: %q", k, s.header[k], got)
				}
			}
			if s.body != "" {
				if got := strings.TrimSpace(rec.Body.String()); got != s.body {
					t.Errorf("body expected: %s, got: %s", s.body, got)
				}
			}
			if s.fields != nil {
				expectFields(t, decodePage(t, rec), s.fields)
			}
			if s.check != nil {
				s.check(t)
			}
		})
	}
}

var pageScript = regexp.MustCompile(`(?s)<script data-page="[^"]*" type="application/json">(.*?)</script>`)

// decodePage decodes the page of an Inertia response or full page load.
func decodePage(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	body := rec.Body.Bytes()
	if rec.Header().Get("X-Inertia") == "" {
		m := pageScript.FindSubmatch(body)
		if m == nil {
			t.Fatalf("expected: page, got: %s", body)
		}
		body = m[1]
	}
	var page map[string]any
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("decode page: %v", err)
	}
	return page
}

func expectFields(t *testing.T, page map[string]any, fields map[string]any) {
	t.Helper()
	for _, path := range slices.Sorted(maps.Keys(fields)) {
		want := fields[path]
		got, ok := lookup(page, path)
		switch {
		case want == absent && ok:
			t.Errorf("%s expected: missing, got: %s", path, encode(got))
		case want == absent:
		case !ok:
			t.Errorf("%s expected: %s, got: missing", path, encode(want))
		case encode(normalize(got)) != encode(normalize(want)):
			t.Errorf("%s expected: %s, got: %s", path, encode(want), encode(got))
		}
	}
}

func lookup(m map[string]any, path string) (any, bool) {
	var cur any = m
	for seg := range strings.SplitSeq(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[seg]
			if !ok {
				return nil, false
			}
			cur = next
		case []any:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}
			cur = v[i]
		default:
			return nil, false
		}
	}
	return cur, true
}

// normalize round-trips v through JSON so values compare by their encoding.
func normalize(v any) any {
	var out any
	json.Unmarshal([]byte(encode(v)), &out)
	return out
}

func encode(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestFullPageLoadAndVisit(t *testing.T) {
	c := setup(t, Config{Version: func(*http.Request) string { return "v1" }}, func(mux *http.ServeMux) {
		handle(mux, "GET /users/{id}", func(w http.ResponseWriter, r *http.Request) error {
			ViewData(r, "theme", "dark")
			return Render(w, r, Comp("Users/Show", Props{"user": map[string]any{"name": "</script>"}}))
		})
	})

	rec := c.do(request(http.MethodGet, "/users/1?tab=posts"))
	body := rec.Body.String()
	for _, want := range []string{
		`<html class="dark">`,
		`<title>Users/Show</title>`,
		`<script data-page="app" type="application/json">`,
		`<div id="app"></div>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("body expected to contain: %q, got: %s", want, body)
		}
	}
	if n := strings.Count(body, "</script>"); n != 1 {
		t.Errorf("</script> count expected: 1, got: %d", n)
	}

	fields := map[string]any{
		"component":       "Users/Show",
		"props.user.name": "</script>",
		"props.errors":    map[string]any{},
		"version":         "v1",
	}
	c.run([]step{
		{
			name:   "full page load",
			req:    request(http.MethodGet, "/users/1?tab=posts"),
			status: http.StatusOK,
			fields: merge(fields, map[string]any{"url": "/users/1?tab=posts"}),
		},
		{
			name:   "inertia visit",
			req:    visit(http.MethodGet, "/users/1", "X-Inertia-Version", "v1"),
			status: http.StatusOK,
			header: map[string]string{
				"X-Inertia":    "true",
				"Vary":         "X-Inertia",
				"Content-Type": "application/json; charset=utf-8",
			},
			fields: merge(fields, map[string]any{"url": "/users/1"}),
		},
	})
}

func merge(a, b map[string]any) map[string]any {
	out := maps.Clone(a)
	maps.Copy(out, b)
	return out
}

func TestVersionMismatch(t *testing.T) {
	c := setup(t, Config{Version: func(*http.Request) string { return "v2" }}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Home", nil))
		})
	})
	c.run([]step{
		{
			name:   "stale visit",
			req:    visit(http.MethodGet, "/?page=2", "X-Inertia-Version", "v1"),
			status: http.StatusConflict,
			header: map[string]string{"X-Inertia-Location": "/?page=2"},
		},
		{
			name:   "stale post",
			req:    visit(http.MethodPost, "/", "X-Inertia-Version", "v1"),
			status: http.StatusOK,
		},
		{
			name:   "current visit",
			req:    visit(http.MethodGet, "/", "X-Inertia-Version", "v2"),
			status: http.StatusOK,
		},
	})
}

func TestSharedProps(t *testing.T) {
	tests := []struct {
		name   string
		share  func(r *http.Request) (Props, error)
		route  func(w http.ResponseWriter, r *http.Request) error
		status int
		fields map[string]any
	}{
		{
			name: "merged with page props",
			share: func(r *http.Request) (Props, error) {
				return Props{
					"app":       "tmpl",
					"auth.user": "taylor",
					"title":     "shared",
					"count":     Lazy(func(ctx context.Context) (int, error) { return 3, nil }),
				}, nil
			},
			route: func(w http.ResponseWriter, r *http.Request) error {
				Share(r, "team", "core")
				return Render(w, r, Comp("Home", Props{"title": "page", "auth.can": []string{"edit"}}))
			},
			status: http.StatusOK,
			fields: map[string]any{
				"props.app":   "tmpl",
				"props.auth":  map[string]any{"user": "taylor", "can": []string{"edit"}},
				"props.title": "page",
				"props.count": 3,
				"props.team":  "core",
				"sharedProps": []string{"app", "auth", "count", "team"},
			},
		},
		{
			name: "later share wins",
			share: func(r *http.Request) (Props, error) {
				return Props{"auth": func(context.Context) (string, error) { return "config", nil }}, nil
			},
			route: func(w http.ResponseWriter, r *http.Request) error {
				Share(r, "auth", "override")
				return Render(w, r, Comp("Home", nil))
			},
			status: http.StatusOK,
			fields: map[string]any{"props.auth": "override"},
		},
		{
			name: "share error",
			share: func(r *http.Request) (Props, error) {
				return nil, &httpError{status: http.StatusForbidden, message: "nope"}
			},
			route: func(w http.ResponseWriter, r *http.Request) error {
				return errors.New("handler should not run")
			},
			status: http.StatusForbidden,
			fields: map[string]any{
				"component":   "Error",
				"props.error": map[string]any{"status": 403, "message": "nope"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := setup(t, Config{Share: test.share, ErrorPage: "Error"}, func(mux *http.ServeMux) {
				handle(mux, "/", test.route)
			})
			c.run([]step{{name: "visit", req: visit(http.MethodGet, "/"), status: test.status, fields: test.fields}})
		})
	}
}

func TestPartialReloadsAndPropTypes(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	fn := func(name string, v any) func(context.Context) (any, error) {
		return func(context.Context) (any, error) {
			mu.Lock()
			defer mu.Unlock()
			calls[name]++
			return v, nil
		}
	}
	expectCalls := func(want map[string]int) func(t *testing.T) {
		return func(t *testing.T) {
			t.Helper()
			mu.Lock()
			defer mu.Unlock()
			for _, k := range slices.Sorted(maps.Keys(want)) {
				if calls[k] != want[k] {
					t.Errorf("%s calls expected: %d, got: %d", k, want[k], calls[k])
				}
			}
		}
	}
	c := setup(t, Config{}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Dashboard", Props{
				"user":     "taylor",
				"lazy":     Lazy(fn("lazy", "l")),
				"plain":    fn("plain", "p"),
				"optional": Optional(fn("optional", "o")),
				"always":   Always("a"),
				"posts":    Defer(fn("posts", []int{1})),
				"stats":    Defer(fn("stats", 120), "sidebar"),
				"broken": Defer(func(context.Context) (int, error) {
					return 0, errors.New("boom")
				}, "sidebar").Rescue(),
			}))
		})
	})

	c.run([]step{
		{
			name:   "full page load",
			req:    request(http.MethodGet, "/"),
			status: http.StatusOK,
			fields: map[string]any{
				"props.user":     "taylor",
				"props.lazy":     "l",
				"props.plain":    "p",
				"props.always":   "a",
				"props.optional": absent,
				"props.posts":    absent,
				"deferredProps":  map[string]any{"default": []string{"posts"}, "sidebar": []string{"broken", "stats"}},
			},
			check: expectCalls(map[string]int{"lazy": 1, "optional": 0, "posts": 0}),
		},
		{
			name:   "only",
			req:    partial("/", "Dashboard", "X-Inertia-Partial-Data", "optional"),
			status: http.StatusOK,
			fields: map[string]any{
				"props.optional": "o",
				"props.always":   "a",
				"props.errors":   map[string]any{},
				"props.user":     absent,
				"props.lazy":     absent,
			},
			check: expectCalls(map[string]int{"lazy": 1, "optional": 1}),
		},
		{
			name:   "except",
			req:    partial("/", "Dashboard", "X-Inertia-Partial-Except", "lazy,plain"),
			status: http.StatusOK,
			fields: map[string]any{
				"props.user":  "taylor",
				"props.lazy":  absent,
				"props.plain": absent,
			},
		},
		{
			name:   "deferred group",
			req:    partial("/", "Dashboard", "X-Inertia-Partial-Data", "broken,stats"),
			status: http.StatusOK,
			fields: map[string]any{
				"props.stats":  120,
				"props.broken": absent,
				"props.posts":  absent,
				"rescuedProps": []string{"broken"},
			},
		},
		{
			name:   "deferred prop",
			req:    partial("/", "Dashboard", "X-Inertia-Partial-Data", "posts"),
			status: http.StatusOK,
			fields: map[string]any{"props.posts": []int{1}},
		},
		{
			name:   "other component",
			req:    partial("/", "Other", "X-Inertia-Partial-Data", "optional"),
			status: http.StatusOK,
			fields: map[string]any{"props.user": "taylor", "props.optional": absent},
		},
	})
}

func TestPropFailure(t *testing.T) {
	tests := []struct {
		name string
		prop any
	}{
		{"error", Lazy(func(context.Context) (int, error) { return 0, errors.New("db down") })},
		{"panic", Lazy(func(context.Context) (int, error) { panic("boom") })},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := setup(t, Config{ErrorPage: "Error"}, func(mux *http.ServeMux) {
				handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
					return Render(w, r, Comp("Home", Props{"x": test.prop}))
				})
			})
			c.run([]step{{
				name:   "visit",
				req:    visit(http.MethodGet, "/"),
				status: http.StatusInternalServerError,
				fields: map[string]any{
					"component":           "Error",
					"props.error.message": "Internal Server Error",
				},
			}})
		})
	}
}

func TestReportError(t *testing.T) {
	tests := []struct {
		name   string
		ssr    *SSR
		route  func(w http.ResponseWriter, r *http.Request) error
		status int
		// noFlash leaves Config.Flash nil.
		noFlash bool
		// err is the expected reported error, or empty when none is reported.
		err string
	}{
		{
			name: "rescued prop",
			route: func(w http.ResponseWriter, r *http.Request) error {
				return Render(w, r, Comp("Home", Props{
					"x": Lazy(func(context.Context) (int, error) { return 0, errors.New("boom") }).Rescue(),
				}))
			},
			status: http.StatusOK,
			err:    `inertia: prop "x": boom`,
		},
		{
			name: "ssr failure",
			ssr:  &SSR{URL: "http://127.0.0.1:1/render"},
			route: func(w http.ResponseWriter, r *http.Request) error {
				return Render(w, r, Comp("Home", nil))
			},
			status: http.StatusOK,
			err:    "inertia: ssr: ",
		},
		{
			name: "server error",
			route: func(w http.ResponseWriter, r *http.Request) error {
				return errors.New("db down")
			},
			status: http.StatusInternalServerError,
			err:    "db down",
		},
		{
			name: "client error",
			route: func(w http.ResponseWriter, r *http.Request) error {
				return &httpError{status: http.StatusNotFound, message: "not found"}
			},
			status: http.StatusNotFound,
		},
		{
			name: "flash dropped without store",
			route: func(w http.ResponseWriter, r *http.Request) error {
				Flash(r, "toast", "saved")
				http.Redirect(w, r, "/next", http.StatusFound)
				return nil
			},
			status:  http.StatusFound,
			noFlash: true,
			err:     "inertia: flash data dropped because Config.Flash is nil",
		},
		{
			name: "flash delivered without store",
			route: func(w http.ResponseWriter, r *http.Request) error {
				Flash(r, "toast", "saved")
				return Render(w, r, Comp("Home", nil))
			},
			status:  http.StatusOK,
			noFlash: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var reported []error
			report := func(_ *http.Request, err error) { reported = append(reported, err) }
			for _, cfg := range []Config{
				{SSR: test.ssr, ReportError: report},
				{SSR: test.ssr},
			} {
				mux := http.NewServeMux()
				handle(mux, "/", test.route)
				cfg.Templates = templates
				if !test.noFlash {
					cfg.Flash = cookieFlash{}
				}
				c := newClient(t, New(cfg).Middleware(mux))
				if rec := c.do(request(http.MethodGet, "/")); rec.Code != test.status {
					t.Errorf("status expected: %d, got: %d", test.status, rec.Code)
				}
			}
			switch {
			case test.err == "" && len(reported) > 0:
				t.Errorf("expected: no error, got: %v", reported)
			case test.err != "" && len(reported) != 1:
				t.Errorf("expected: 1 error, got: %v", reported)
			case test.err != "" && !strings.HasPrefix(reported[0].Error(), test.err):
				t.Errorf("expected: %q, got: %q", test.err, reported[0])
			}
		})
	}
}

func TestMergeOnceAndScroll(t *testing.T) {
	expires := time.UnixMilli(1_900_000_000_000)
	c := setup(t, Config{}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Feed", Props{
				"posts":    Merge([]int{3, 4}).MatchOn("id"),
				"messages": Merge(map[string]any{"data": []int{1}}).AppendAt("data").Prepend(),
				"settings": DeepMerge(map[string]any{"a": 1}),
				"plans":    Once([]string{"pro"}).Until(expires),
				"forever":  Once("x"),
				"feed": Scroll(func(context.Context) ([]int, ScrollMeta, error) {
					return []int{1, 2}, ScrollMeta{CurrentPage: 1, NextPage: 2}, nil
				}),
			}))
		})
	})

	c.run([]step{
		{
			name:   "full page load",
			req:    request(http.MethodGet, "/"),
			status: http.StatusOK,
			fields: map[string]any{
				"mergeProps":        []string{"posts", "feed.data"},
				"prependProps":      []string{"messages.data"},
				"deepMergeProps":    []string{"settings"},
				"matchPropsOn":      []string{"posts.id"},
				"onceProps.plans":   map[string]any{"prop": "plans", "expiresAt": 1_900_000_000_000},
				"onceProps.forever": map[string]any{"prop": "forever", "expiresAt": nil},
				"scrollProps.feed":  map[string]any{"pageName": "page", "currentPage": 1, "previousPage": nil, "nextPage": 2, "reset": false},
				"props.feed":        map[string]any{"data": []int{1, 2}},
				"props.plans":       []string{"pro"},
			},
		},
		{
			name: "except once and reset",
			req: visit(http.MethodGet, "/",
				"X-Inertia-Except-Once-Props", "plans",
				"X-Inertia-Reset", "posts,feed",
			),
			status: http.StatusOK,
			fields: map[string]any{
				"props.plans":            absent,
				"props.forever":          "x",
				"onceProps.plans.prop":   "plans",
				"scrollProps.feed.reset": true,
				"mergeProps":             absent,
			},
		},
		{
			name:   "reload once prop",
			req:    partial("/", "Feed", "X-Inertia-Partial-Data", "plans"),
			status: http.StatusOK,
			fields: map[string]any{"props.plans": []string{"pro"}},
		},
	})
}

type showUserPage struct {
	User    string         `json:"user"`
	CanEdit bool           `json:"canEdit"`
	Secret  string         `json:"-"`
	Notice  string         `json:"notice,omitempty"`
	Posts   Prop[[]string] `json:"posts"`
	Missing Prop[int]      `json:"missing"`
}

func (p showUserPage) Component() Component { return Comp("Users/Show", p) }

func TestStructPage(t *testing.T) {
	c := setup(t, Config{}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, showUserPage{
				User:    "taylor",
				CanEdit: true,
				Secret:  "x",
				Posts:   Defer(func(context.Context) ([]string, error) { return []string{"a"}, nil }),
			})
		})
	})
	c.run([]step{
		{
			name:   "full page load",
			req:    request(http.MethodGet, "/"),
			status: http.StatusOK,
			fields: map[string]any{
				"component":     "Users/Show",
				"props.user":    "taylor",
				"props.canEdit": true,
				"props.missing": nil,
				"props.Secret":  absent,
				"props.notice":  absent,
				"props.posts":   absent,
				"deferredProps": map[string]any{"default": []string{"posts"}},
			},
		},
		{
			name:   "deferred prop",
			req:    partial("/", "Users/Show", "X-Inertia-Partial-Data", "posts"),
			status: http.StatusOK,
			fields: map[string]any{"props.posts": []string{"a"}},
		},
	})
}

func TestRedirects(t *testing.T) {
	c := setup(t, Config{}, func(mux *http.ServeMux) {
		mux.HandleFunc("/to", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/next", http.StatusFound)
		})
		mux.HandleFunc("/fragment", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "/next#section", http.StatusFound)
		})
		mux.HandleFunc("/external", func(w http.ResponseWriter, r *http.Request) {
			Location(w, r, "https://billing.example.com")
		})
	})
	c.run([]step{
		{
			name:   "put",
			req:    visit(http.MethodPut, "/to"),
			status: http.StatusSeeOther,
			header: map[string]string{"Location": "/next"},
		},
		{
			name:   "patch",
			req:    visit(http.MethodPatch, "/to"),
			status: http.StatusSeeOther,
			header: map[string]string{"Location": "/next"},
		},
		{
			name:   "delete",
			req:    visit(http.MethodDelete, "/to"),
			status: http.StatusSeeOther,
			header: map[string]string{"Location": "/next"},
		},
		{
			name:   "post",
			req:    visit(http.MethodPost, "/to"),
			status: http.StatusFound,
			header: map[string]string{"Location": "/next"},
		},
		{
			name:   "fragment",
			req:    visit(http.MethodGet, "/fragment"),
			status: http.StatusConflict,
			header: map[string]string{"X-Inertia-Redirect": "/next#section"},
		},
		{
			name:   "external visit",
			req:    visit(http.MethodGet, "/external"),
			status: http.StatusConflict,
			header: map[string]string{"X-Inertia-Location": "https://billing.example.com"},
		},
		{
			name:   "external page load",
			req:    request(http.MethodGet, "/external"),
			status: http.StatusFound,
			header: map[string]string{"Location": "https://billing.example.com"},
		},
	})
}

func TestFlashAndValidation(t *testing.T) {
	c := setup(t, Config{}, func(mux *http.ServeMux) {
		handle(mux, "GET /form", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Form", nil))
		})
		handle(mux, "POST /form", func(w http.ResponseWriter, r *http.Request) error {
			Flash(r, "toast", "Saved!")
			http.Redirect(w, r, "/form", http.StatusFound)
			return nil
		})
		handle(mux, "POST /invalid", func(w http.ResponseWriter, r *http.Request) error {
			return Invalid(w, r, map[string]string{"title": "The title field is required."})
		})
		handle(mux, "PUT /details", func(w http.ResponseWriter, r *http.Request) error {
			return &httpError{status: 422, message: "Invalid input", data: map[string]any{
				"details": map[string][]string{"name": {"taken", "too short"}},
			}}
		})
		handle(mux, "GET /broken", func(w http.ResponseWriter, r *http.Request) error {
			Flash(r, "toast", "Kept")
			return Render(w, r, Comp("Form", Props{"list": []Prop[int]{Value(1)}}))
		})
		handle(mux, "GET /direct", func(w http.ResponseWriter, r *http.Request) error {
			Flash(r, "toast", "Welcome back!")
			return Render(w, r, Comp("Home", nil))
		})
	})

	c.run([]step{
		{
			name:   "flash and redirect",
			req:    visit(http.MethodPost, "/form"),
			status: http.StatusFound,
			header: map[string]string{"Location": "/form"},
		},
		{
			name:   "prefetch keeps flash",
			req:    visit(http.MethodGet, "/form", "Purpose", "prefetch"),
			status: http.StatusOK,
			fields: map[string]any{"flash": absent},
		},
		{
			name:   "visit receives flash",
			req:    visit(http.MethodGet, "/form"),
			status: http.StatusOK,
			fields: map[string]any{"flash.toast": "Saved!"},
		},
		{
			name:   "flash is delivered once",
			req:    visit(http.MethodGet, "/form"),
			status: http.StatusOK,
			fields: map[string]any{"flash": absent},
		},
		{
			name:   "invalid redirects back",
			req:    visit(http.MethodPost, "/invalid", "Referer", "http://example.com/form"),
			status: http.StatusFound,
			header: map[string]string{"Location": "http://example.com/form"},
		},
		{
			name:   "visit receives errors",
			req:    visit(http.MethodGet, "/form"),
			status: http.StatusOK,
			fields: map[string]any{"props.errors.title": "The title field is required."},
		},
		{
			name:   "errors are delivered once",
			req:    visit(http.MethodGet, "/form"),
			status: http.StatusOK,
			fields: map[string]any{"props.errors": map[string]any{}},
		},
		{
			name:   "error details redirect back",
			req:    visit(http.MethodPut, "/details", "Referer", "/form", "X-Inertia-Error-Bag", "profile"),
			status: http.StatusSeeOther,
			header: map[string]string{"Location": "/form"},
		},
		{
			name:   "visit receives error bag",
			req:    visit(http.MethodGet, "/form"),
			status: http.StatusOK,
			fields: map[string]any{"props.errors.profile.name": []string{"taken", "too short"}},
		},
		{
			name:   "failed render keeps flash",
			req:    visit(http.MethodGet, "/broken"),
			status: http.StatusInternalServerError,
		},
		{
			name:   "next visit receives kept flash",
			req:    visit(http.MethodGet, "/form"),
			status: http.StatusOK,
			fields: map[string]any{"flash.toast": "Kept"},
		},
		{
			name:   "flash without redirect",
			req:    visit(http.MethodGet, "/direct"),
			status: http.StatusOK,
			fields: map[string]any{"flash.toast": "Welcome back!"},
		},
	})
}

func TestHandleError(t *testing.T) {
	c := setup(t, Config{ErrorPage: "Error"}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return &httpError{status: http.StatusNotFound, message: "Post not found"}
		})
	})
	c.run([]step{
		{
			name:   "error page",
			req:    request(http.MethodGet, "/"),
			status: http.StatusNotFound,
			fields: map[string]any{
				"component":   "Error",
				"props.error": map[string]any{"status": 404, "message": "Post not found"},
			},
		},
		{
			name:   "json",
			req:    request(http.MethodGet, "/", "Accept", "application/json"),
			status: http.StatusNotFound,
			body:   `{"error":"Post not found"}`,
		},
	})

	t.Run("without middleware", func(t *testing.T) {
		rec := httptest.NewRecorder()
		r := request(http.MethodGet, "/")
		err := Render(rec, r, Comp("Home", nil))
		if err == nil {
			t.Fatal("expected: error, got: nil")
		}
		HandleError(rec, r, err)
		if rec.Code != http.StatusInternalServerError {
			t.Errorf("status expected: %d, got: %d", http.StatusInternalServerError, rec.Code)
		}
	})
}

func TestHistoryAndBigIntegers(t *testing.T) {
	c := setup(t, Config{EncryptHistory: true}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Home", nil))
		})
		handle(mux, "/public", func(w http.ResponseWriter, r *http.Request) error {
			EncryptHistory(r, false)
			ClearHistory(r)
			PreserveBigIntegers(r)
			return Render(w, r, Comp("Public", Props{
				"id":    int64(9007199254740993),
				"small": 42,
				"ids":   []uint64{18446744073709551615},
				"float": 1.5,
			}))
		})
	})
	c.run([]step{
		{
			name:   "encrypted",
			req:    request(http.MethodGet, "/"),
			status: http.StatusOK,
			fields: map[string]any{"encryptHistory": true},
		},
		{
			name:   "per request",
			req:    request(http.MethodGet, "/public"),
			status: http.StatusOK,
			fields: map[string]any{
				"encryptHistory":      absent,
				"clearHistory":        true,
				"preserveBigIntegers": true,
				"props.id":            map[string]any{"$bigint": "9007199254740993"},
				"props.ids.0":         map[string]any{"$bigint": "18446744073709551615"},
				"props.small":         42,
				"props.float":         1.5,
			},
		},
	})
}

func TestSSR(t *testing.T) {
	var got map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &got)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"head":["<title inertia>SSR</title>"],"body":"<div id=\"app\" data-server-rendered=\"true\">hi</div>"}`))
	}))
	defer server.Close()

	c := setup(t, Config{SSR: &SSR{URL: server.URL}}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Home", Props{"a": 1}))
		})
	})

	tests := []struct {
		name string
		req  *http.Request
		// body is expected in the response, or empty when SSR is skipped.
		body []string
	}{
		{
			name: "full page load",
			req:  request(http.MethodGet, "/"),
			body: []string{`<title inertia>SSR</title>`, `data-server-rendered="true">hi</div>`},
		},
		{
			name: "inertia visit",
			req:  visit(http.MethodGet, "/"),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got = nil
			rec := c.do(test.req)
			if rec.Code != http.StatusOK {
				t.Errorf("status expected: %d, got: %d", http.StatusOK, rec.Code)
			}
			for _, want := range test.body {
				if !strings.Contains(rec.Body.String(), want) {
					t.Errorf("body expected to contain: %q, got: %s", want, rec.Body)
				}
			}
			switch {
			case test.body == nil && got != nil:
				t.Errorf("expected: no SSR request, got: %v", got)
			case test.body != nil && !reflect.DeepEqual(got["component"], "Home"):
				t.Errorf("SSR component expected: %q, got: %v", "Home", got["component"])
			}
		})
	}
}

func TestJSONMarshal(t *testing.T) {
	// marshal does not escape HTML, unlike json.Marshal, so its output shows
	// which encoder ran.
	marshal := func(v any) ([]byte, error) {
		var buf bytes.Buffer
		enc := json.NewEncoder(&buf)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
		return bytes.TrimSpace(buf.Bytes()), nil
	}
	mux := http.NewServeMux()
	handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
		return Render(w, r, Comp("Home", Props{"html": "</script><b>"}))
	})
	handle(mux, "/error", func(w http.ResponseWriter, r *http.Request) error {
		return &httpError{status: http.StatusNotFound, message: "<b>missing</b>"}
	})
	c := newClient(t, New(Config{Templates: templates, JSONMarshal: marshal}).Middleware(mux))

	tests := []struct {
		name     string
		req      *http.Request
		contains string
		excludes string
	}{
		{
			name:     "inertia visit",
			req:      visit(http.MethodGet, "/"),
			contains: `"html":"</script><b>"`,
		},
		{
			name:     "full page escapes html",
			req:      request(http.MethodGet, "/"),
			contains: `\u003c/script\u003e\u003cb\u003e`,
			excludes: "</script><b>",
		},
		{
			name:     "json error",
			req:      request(http.MethodGet, "/error", "Accept", "application/json"),
			contains: `"error":"<b>missing</b>"`,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			body := c.do(test.req).Body.String()
			if !strings.Contains(body, test.contains) {
				t.Errorf("expected body to contain: %s, got: %s", test.contains, body)
			}
			if test.excludes != "" && strings.Contains(body, test.excludes) {
				t.Errorf("expected body not to contain: %s, got: %s", test.excludes, body)
			}
		})
	}
}

func TestNewWithoutTemplates(t *testing.T) {
	defer func() {
		if r := recover(); r != "inertia: Config.Templates is nil" {
			t.Errorf("expected panic: %q, got: %v", "inertia: Config.Templates is nil", r)
		}
	}()
	New(Config{})
}

func TestURLKeepsStrippedPrefix(t *testing.T) {
	in := New(Config{Templates: templates})
	c := newClient(t, http.StripPrefix("/admin", in.Middleware(Handler(Comp("Home", nil)))))
	c.run([]step{
		{
			name:   "inertia visit",
			req:    visit(http.MethodGet, "/admin/users?x=1"),
			status: http.StatusOK,
			fields: map[string]any{"url": "/admin/users?x=1"},
		},
		{
			name:   "full page load",
			req:    request(http.MethodGet, "/admin/users"),
			status: http.StatusOK,
			fields: map[string]any{"url": "/admin/users"},
		},
	})
}

type homePage struct {
	Title string `json:"title"`
}

func (p homePage) Component() Component { return Comp("Home", p) }

// redirectPage renders another page's component.
type redirectPage struct{ title string }

func (p redirectPage) Component() Component { return homePage{Title: p.title} }

type selfPage struct{}

func (p selfPage) Component() Component { return p }

type nilPage struct{}

func (nilPage) Component() Component { return nil }

func TestComponent(t *testing.T) {
	tests := []struct {
		name   string
		c      Component
		status int
		fields map[string]any
	}{
		{"nil props", Comp("Home", nil), http.StatusOK, map[string]any{"component": "Home", "props": map[string]any{"errors": map[string]any{}}}},
		{"props", Comp("Home", Props{"title": "a"}), http.StatusOK, map[string]any{"props.title": "a"}},
		{"map", Comp("Home", map[string]any{"title": "a"}), http.StatusOK, map[string]any{"props.title": "a"}},
		{"struct", Comp("Home", homePage{Title: "a"}), http.StatusOK, map[string]any{"props.title": "a"}},
		{"struct pointer", Comp("Home", &homePage{Title: "a"}), http.StatusOK, map[string]any{"props.title": "a"}},
		{"nil struct pointer", Comp("Home", (*homePage)(nil)), http.StatusOK, map[string]any{"props.title": absent}},
		{"type", homePage{Title: "a"}, http.StatusOK, map[string]any{"component": "Home", "props.title": "a"}},
		{"delegating type", redirectPage{title: "b"}, http.StatusOK, map[string]any{"component": "Home", "props.title": "b"}},
		{"invalid props", Comp("Home", 42), http.StatusInternalServerError, nil},
		{"no name", Comp("", nil), http.StatusInternalServerError, nil},
		{"nil", nil, http.StatusInternalServerError, nil},
		{"nil component method", nilPage{}, http.StatusInternalServerError, nil},
		{"self-returning component", selfPage{}, http.StatusInternalServerError, nil},
		{"typed map", Comp("Home", map[string]string{"title": "a"}), http.StatusOK, map[string]any{"props.title": "a"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := setup(t, Config{}, func(mux *http.ServeMux) {
				handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
					return Render(w, r, test.c)
				})
			})
			c.run([]step{{name: "visit", req: visit(http.MethodGet, "/"), status: test.status, fields: test.fields}})
		})
	}

	name, props := Info(redirectPage{title: "b"})
	if name != "Home" || props != (homePage{Title: "b"}) {
		t.Errorf("expected: (Home, %v), got: (%s, %v)", homePage{Title: "b"}, name, props)
	}
}

type authProps struct {
	Name  string         `json:"name"`
	User  Prop[string]   `json:"user"`
	Posts Prop[[]string] `json:"posts"`
	Bio   string         `json:"bio,omitempty"`
}

type node struct {
	Value Prop[int] `json:"value"`
	Next  *node     `json:"next"`
}

type dashboardPage struct {
	Auth    authProps  `json:"auth"`
	Account *authProps `json:"account"`
	List    node       `json:"list"`
	Plain   struct {
		At time.Time `json:"at"`
	} `json:"plain"`
}

func (p dashboardPage) Component() Component { return Comp("Dashboard", p) }

func TestNestedStructProps(t *testing.T) {
	str := func(v string) func(context.Context) (string, error) {
		return func(context.Context) (string, error) { return v, nil }
	}
	at := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	page := dashboardPage{
		Auth: authProps{
			Name:  "taylor",
			User:  Lazy(str("lazy user")),
			Posts: Defer(func(context.Context) ([]string, error) { return []string{"a"}, nil }),
		},
		List: node{Value: Value(1), Next: &node{Value: Lazy(func(context.Context) (int, error) { return 2, nil })}},
	}
	page.Plain.At = at

	c := setup(t, Config{Share: func(r *http.Request) (Props, error) {
		return Props{"auth.shared": "replaced"}, nil
	}}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, page)
		})
		handle(mux, "/props", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Dashboard", Props{"auth": page.Auth}))
		})
		handle(mux, "/slice", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Dashboard", Props{"list": []Prop[int]{Value(1)}}))
		})
		handle(mux, "/cycle", func(w http.ResponseWriter, r *http.Request) error {
			n := &node{Value: Value(1)}
			n.Next = n
			return Render(w, r, Comp("Dashboard", Props{"list": n}))
		})
		handle(mux, "/map", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Dashboard", Props{"nested": Props{"user": Value(1)}}))
		})
	})
	c.run([]step{
		{
			name:   "struct page",
			req:    request(http.MethodGet, "/"),
			status: http.StatusOK,
			fields: map[string]any{
				"props.auth":        map[string]any{"name": "taylor", "user": "lazy user"},
				"props.account":     nil,
				"props.list":        map[string]any{"value": 1, "next": map[string]any{"value": 2, "next": nil}},
				"props.plain.at":    at,
				"deferredProps":     map[string]any{"default": []string{"auth.posts"}},
				"props.auth.shared": absent,
				"sharedProps":       absent,
			},
		},
		{
			name:   "nested partial reload",
			req:    partial("/", "Dashboard", "X-Inertia-Partial-Data", "auth.posts"),
			status: http.StatusOK,
			fields: map[string]any{
				"props.auth": map[string]any{"posts": []string{"a"}},
				"props.list": absent,
			},
		},
		{
			name:   "struct in props",
			req:    request(http.MethodGet, "/props"),
			status: http.StatusOK,
			fields: map[string]any{
				"props.auth":    map[string]any{"name": "taylor", "user": "lazy user"},
				"deferredProps": map[string]any{"default": []string{"auth.posts"}},
			},
		},
		{
			name:   "prop in slice",
			req:    request(http.MethodGet, "/slice"),
			status: http.StatusInternalServerError,
		},
		{
			name:   "cyclic struct",
			req:    request(http.MethodGet, "/cycle"),
			status: http.StatusInternalServerError,
		},
		{
			name:   "prop in nested props",
			req:    request(http.MethodGet, "/map"),
			status: http.StatusInternalServerError,
		},
	})
}

func TestPropChaining(t *testing.T) {
	base := Lazy(func(context.Context) ([]int, error) { return []int{1}, nil })
	merged := base.Merge().MatchOn("id")
	matched := merged.MatchOn("slug")
	c := setup(t, Config{}, func(mux *http.ServeMux) {
		handle(mux, "/", func(w http.ResponseWriter, r *http.Request) error {
			return Render(w, r, Comp("Home", Props{
				"base":    base,
				"merged":  merged,
				"matched": matched,
				"always":  Lazy(func(context.Context) (string, error) { return "a", nil }).Always(),
				"fn":      Merge(func(context.Context) ([]int, error) { return []int{2}, nil }),
				"zero":    Prop[int]{},
			}))
		})
	})
	c.run([]step{
		{
			name:   "full page load",
			req:    request(http.MethodGet, "/"),
			status: http.StatusOK,
			fields: map[string]any{
				"mergeProps":   []string{"fn", "matched", "merged"},
				"props.fn":     []int{2},
				"matchPropsOn": []string{"matched.id", "matched.slug", "merged.id"},
				"props.base":   []int{1},
				"props.zero":   nil,
			},
		},
		{
			name:   "always lazy",
			req:    partial("/", "Home", "X-Inertia-Partial-Data", "base"),
			status: http.StatusOK,
			fields: map[string]any{"props.always": "a", "props.merged": absent},
		},
	})
}
