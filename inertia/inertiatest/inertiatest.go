// Package inertiatest tests handlers that render Inertia pages.
//
//	client := inertiatest.New(t, handler)
//	client.Get("/users/1").
//		AssertStatus(http.StatusOK).
//		AssertInertia("Users/Show").
//		AssertProp("user.name", "Taylor").
//		AssertPropMissing("user.password")
package inertiatest

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/eriicafes/tmpl/inertia"
)

var baseURL, _ = url.Parse("http://example.com")

// Client sends requests to a handler and keeps cookies between them.
type Client struct {
	T       testing.TB
	Handler http.Handler
	// Header is added to every request.
	Header http.Header
	// Version is sent as X-Inertia-Version on Inertia visits. It is updated from
	// every page the client receives.
	Version string

	jar http.CookieJar
}

// New returns a client for handler.
func New(t testing.TB, handler http.Handler) *Client {
	jar, _ := cookiejar.New(nil)
	return &Client{T: t, Handler: handler, Header: http.Header{}, jar: jar}
}

// Get performs a full page load, as a browser's first visit does.
func (c *Client) Get(path string) *Response {
	c.T.Helper()
	return c.Do(httptest.NewRequest(http.MethodGet, path, nil))
}

// Visit performs an Inertia GET visit.
func (c *Client) Visit(path string) *Response {
	c.T.Helper()
	return c.Do(c.InertiaRequest(http.MethodGet, path, nil))
}

// Post sends body as JSON in an Inertia POST visit.
func (c *Client) Post(path string, body any) *Response {
	c.T.Helper()
	return c.Do(c.InertiaRequest(http.MethodPost, path, body))
}

// Put sends body as JSON in an Inertia PUT visit.
func (c *Client) Put(path string, body any) *Response {
	c.T.Helper()
	return c.Do(c.InertiaRequest(http.MethodPut, path, body))
}

// Patch sends body as JSON in an Inertia PATCH visit.
func (c *Client) Patch(path string, body any) *Response {
	c.T.Helper()
	return c.Do(c.InertiaRequest(http.MethodPatch, path, body))
}

// Delete sends an Inertia DELETE visit.
func (c *Client) Delete(path string) *Response {
	c.T.Helper()
	return c.Do(c.InertiaRequest(http.MethodDelete, path, nil))
}

// InertiaRequest returns a request with Inertia's headers and body encoded as JSON.
func (c *Client) InertiaRequest(method, path string, body any) *http.Request {
	c.T.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			c.T.Fatalf("inertiatest: encode body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("X-Inertia", "true")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	req.Header.Set("Accept", "text/html, application/xhtml+xml")
	if c.Version != "" {
		req.Header.Set("X-Inertia-Version", c.Version)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

// Do sends req to the handler with the client's headers and cookies.
func (c *Client) Do(req *http.Request) *Response {
	c.T.Helper()
	for k, v := range c.Header {
		for _, s := range v {
			req.Header.Add(k, s)
		}
	}
	u := baseURL.ResolveReference(req.URL)
	for _, cookie := range c.jar.Cookies(u) {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	c.Handler.ServeHTTP(rec, req)
	c.jar.SetCookies(u, rec.Result().Cookies())
	return &Response{T: c.T, Client: c, Request: req, Recorder: rec}
}

// Response is a handler's response.
type Response struct {
	T        testing.TB
	Client   *Client
	Request  *http.Request
	Recorder *httptest.ResponseRecorder

	page *inertia.PageObject
	data map[string]any
}

// Status returns the response's status code.
func (r *Response) Status() int {
	return r.Recorder.Code
}

// AssertStatus asserts the response's status code.
func (r *Response) AssertStatus(code int) *Response {
	r.T.Helper()
	if r.Recorder.Code != code {
		r.T.Errorf("inertiatest: status = %d, want %d\n%s", r.Recorder.Code, code, r.Recorder.Body)
	}
	return r
}

// AssertRedirect asserts that the response redirects to location.
func (r *Response) AssertRedirect(location string) *Response {
	r.T.Helper()
	code := r.Recorder.Code
	if code < 300 || code >= 400 {
		r.T.Errorf("inertiatest: status = %d, want a redirect", code)
	}
	if got := r.Recorder.Header().Get("Location"); got != location {
		r.T.Errorf("inertiatest: redirect to %q, want %q", got, location)
	}
	return r
}

var pageScript = regexp.MustCompile(`(?s)<script data-page="[^"]*" type="application/json">(.*?)</script>`)

// Page returns the rendered page, from the JSON of an Inertia visit or the
// root view of a full page load.
func (r *Response) Page() *inertia.PageObject {
	r.T.Helper()
	if r.page != nil {
		return r.page
	}
	body := r.Recorder.Body.Bytes()
	if r.Recorder.Header().Get("X-Inertia") == "" {
		m := pageScript.FindSubmatch(body)
		if m == nil {
			r.T.Fatalf("inertiatest: response is not an Inertia page (status %d)\n%s", r.Recorder.Code, body)
		}
		body = m[1]
	}
	var page inertia.PageObject
	if err := json.Unmarshal(body, &page); err != nil {
		r.T.Fatalf("inertiatest: decode page: %v", err)
	}
	var data map[string]any
	json.Unmarshal(body, &data)
	r.page, r.data = &page, data
	r.Client.Version = page.Version
	return r.page
}

// AssertInertia asserts the page's component.
func (r *Response) AssertInertia(component string) *Response {
	r.T.Helper()
	if got := r.Page().Component; got != component {
		r.T.Errorf("inertiatest: component = %q, want %q", got, component)
	}
	return r
}

// AssertProp asserts the prop at a dotted path, such as "user.name" or
// "users.0.name". want is compared by the JSON it encodes to.
func (r *Response) AssertProp(path string, want any) *Response {
	r.T.Helper()
	got, ok := Lookup(r.Page().Props, path)
	if !ok {
		r.T.Errorf("inertiatest: prop %q is missing", path)
		return r
	}
	if !jsonEqual(got, want) {
		r.T.Errorf("inertiatest: prop %q = %s, want %s", path, encode(got), encode(want))
	}
	return r
}

// AssertPropMissing asserts that the page has no prop at path.
func (r *Response) AssertPropMissing(path string) *Response {
	r.T.Helper()
	if got, ok := Lookup(r.Page().Props, path); ok {
		r.T.Errorf("inertiatest: prop %q = %s, want it missing", path, encode(got))
	}
	return r
}

// AssertDeferred asserts that the page loads each prop after it renders.
func (r *Response) AssertDeferred(props ...string) *Response {
	r.T.Helper()
	page := r.Page()
	for _, p := range props {
		found := false
		for _, group := range page.DeferredProps {
			found = found || slices.Contains(group, p)
		}
		if !found {
			r.T.Errorf("inertiatest: prop %q is not deferred", p)
		}
	}
	return r
}

// AssertFlash asserts the page's flash data at a dotted path.
func (r *Response) AssertFlash(path string, want any) *Response {
	r.T.Helper()
	got, ok := Lookup(r.Page().Flash, path)
	if !ok {
		r.T.Errorf("inertiatest: flash %q is missing", path)
		return r
	}
	if !jsonEqual(got, want) {
		r.T.Errorf("inertiatest: flash %q = %s, want %s", path, encode(got), encode(want))
	}
	return r
}

// AssertPage asserts a field of the page object, such as "mergeProps" or "onceProps.plans".
func (r *Response) AssertPage(path string, want any) *Response {
	r.T.Helper()
	r.Page()
	got, ok := Lookup(r.data, path)
	if !ok {
		r.T.Errorf("inertiatest: page field %q is missing", path)
		return r
	}
	if !jsonEqual(got, want) {
		r.T.Errorf("inertiatest: page field %q = %s, want %s", path, encode(got), encode(want))
	}
	return r
}

// Reload reloads the page with an Inertia visit.
func (r *Response) Reload() *Response {
	r.T.Helper()
	return r.Client.Visit(r.Page().URL)
}

// ReloadOnly reloads only the given props, like router.reload({ only }).
func (r *Response) ReloadOnly(props ...string) *Response {
	r.T.Helper()
	return r.partial("X-Inertia-Partial-Data", props)
}

// ReloadExcept reloads every prop except the given ones, like router.reload({ except }).
func (r *Response) ReloadExcept(props ...string) *Response {
	r.T.Helper()
	return r.partial("X-Inertia-Partial-Except", props)
}

// LoadDeferredProps fetches every deferred prop, as the client does after the page mounts.
func (r *Response) LoadDeferredProps() *Response {
	r.T.Helper()
	var props []string
	for _, group := range r.Page().DeferredProps {
		props = append(props, group...)
	}
	return r.ReloadOnly(props...)
}

// LoadDeferredGroups fetches the deferred props of the given groups.
func (r *Response) LoadDeferredGroups(groups ...string) *Response {
	r.T.Helper()
	var props []string
	for _, g := range groups {
		props = append(props, r.Page().DeferredProps[g]...)
	}
	return r.ReloadOnly(props...)
}

func (r *Response) partial(header string, props []string) *Response {
	r.T.Helper()
	page := r.Page()
	req := r.Client.InertiaRequest(http.MethodGet, page.URL, nil)
	req.Header.Set("X-Inertia-Partial-Component", page.Component)
	req.Header.Set(header, strings.Join(props, ","))
	return r.Client.Do(req)
}

// Prop decodes the prop at a dotted path into T.
func Prop[T any](r *Response, path string) T {
	r.T.Helper()
	return decodeAt[T](r, r.Page().Props, "prop", path)
}

// Flash decodes the flash data at a dotted path into T.
func Flash[T any](r *Response, path string) T {
	r.T.Helper()
	return decodeAt[T](r, r.Page().Flash, "flash", path)
}

func decodeAt[T any](r *Response, m map[string]any, kind, path string) T {
	r.T.Helper()
	var out T
	v, ok := Lookup(m, path)
	if !ok {
		r.T.Fatalf("inertiatest: %s %q is missing", kind, path)
	}
	b, _ := json.Marshal(v)
	if err := json.Unmarshal(b, &out); err != nil {
		r.T.Fatalf("inertiatest: decode %s %q: %v", kind, path, err)
	}
	return out
}

// Lookup returns the value at a dotted path in decoded JSON. Numeric segments
// index into lists.
func Lookup(m map[string]any, path string) (any, bool) {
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

func jsonEqual(got, want any) bool {
	var g, w any
	gb, err1 := json.Marshal(got)
	wb, err2 := json.Marshal(want)
	if err1 != nil || err2 != nil {
		return false
	}
	json.Unmarshal(gb, &g)
	json.Unmarshal(wb, &w)
	return reflect.DeepEqual(g, w)
}

func encode(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
