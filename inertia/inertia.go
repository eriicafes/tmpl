// Package inertia implements the server side of the Inertia.js protocol for
// net/http handlers, rendering the root view with tmpl.
//
// https://inertiajs.com
package inertia

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/eriicafes/tmpl"
)

// Config configures Inertia. Every field except Templates is optional.
type Config struct {
	// Templates holds the root view.
	Templates *tmpl.Templates

	// RootView returns the template rendered on full page loads.
	// It defaults to tmpl.Tmpl("app", root).
	RootView func(root Root) tmpl.Template

	// RootID is the id of the element the page mounts in. It defaults to "app"
	// and must match the id used by createInertiaApp.
	RootID string

	// Version returns the current asset version. Clients with a different
	// version perform a full page reload. Use vite.Vite.Version for a
	// version that changes with every build.
	Version func(r *http.Request) string

	// Share returns props shared with every page. It runs before the handler,
	// so wrap values the handler may change in Lazy.
	Share func(r *http.Request) (Props, error)

	// ErrorPage is the component HandleError renders errors with.
	// The component receives an "error" prop with the status and message.
	ErrorPage string

	// EncryptHistory encrypts every page in the browser's history state.
	EncryptHistory bool

	// PreserveBigIntegers sends integers larger than JavaScript can hold exactly
	// as BigInt values.
	PreserveBigIntegers bool

	// Flash stores flash data and validation errors across a redirect.
	// Without it, flash data set before a redirect is dropped and reported
	// with ReportError.
	// session.NewFlashCookie[inertia.Flashed] from httpx satisfies it.
	Flash FlashStore

	// SSR enables server-side rendering of full page loads.
	SSR *SSR

	// JSONMarshal encodes JSON responses. It defaults to json.Marshal.
	JSONMarshal func(v any) ([]byte, error)

	// ReportError reports errors that do not fail the request, such as a failed
	// SSR render or a rescued prop, and server errors handled by HandleError.
	// Errors are discarded when it is nil.
	ReportError func(r *http.Request, err error)
}

// Inertia renders Inertia pages. Create one with New and wrap your routes with
// Middleware.
type Inertia struct {
	cfg Config
}

// New creates an Inertia instance. It panics if cfg.Templates is nil.
func New(cfg Config) *Inertia {
	if cfg.Templates == nil {
		panic("inertia: Config.Templates is nil")
	}
	if cfg.RootView == nil {
		cfg.RootView = func(root Root) tmpl.Template { return tmpl.Tmpl("app", root) }
	}
	if cfg.RootID == "" {
		cfg.RootID = "app"
	}
	if cfg.JSONMarshal == nil {
		cfg.JSONMarshal = json.Marshal
	}
	return &Inertia{cfg: cfg}
}

// reportError reports err with Config.ReportError, if set.
func (in *Inertia) reportError(r *http.Request, err error) {
	if in.cfg.ReportError != nil {
		in.cfg.ReportError(r, err)
	}
}

// Root is the data of the root view.
type Root struct {
	// Component is the page component's name, such as "Users/Show".
	Component string
	// Props are the page's resolved props.
	Props map[string]any
	// URL is the page's URL.
	URL string
	// Version is the asset version.
	Version string
	// Head holds head tags returned by server-side rendering.
	Head template.HTML
	// Body holds the page data and the element the page mounts in.
	Body template.HTML
	// Data holds values passed with ViewData.
	Data map[string]any
}

// PageObject is the page sent to the client.
type PageObject struct {
	Component           string                `json:"component"`
	Props               map[string]any        `json:"props"`
	URL                 string                `json:"url"`
	Version             string                `json:"version"`
	EncryptHistory      bool                  `json:"encryptHistory,omitempty"`
	ClearHistory        bool                  `json:"clearHistory,omitempty"`
	PreserveBigIntegers bool                  `json:"preserveBigIntegers,omitempty"`
	MergeProps          []string              `json:"mergeProps,omitempty"`
	PrependProps        []string              `json:"prependProps,omitempty"`
	DeepMergeProps      []string              `json:"deepMergeProps,omitempty"`
	MatchPropsOn        []string              `json:"matchPropsOn,omitempty"`
	ScrollProps         map[string]ScrollMeta `json:"scrollProps,omitempty"`
	DeferredProps       map[string][]string   `json:"deferredProps,omitempty"`
	RescuedProps        []string              `json:"rescuedProps,omitempty"`
	SharedProps         []string              `json:"sharedProps,omitempty"`
	OnceProps           map[string]OnceProp   `json:"onceProps,omitempty"`
	Flash               map[string]any        `json:"flash,omitempty"`
}

// OnceProp describes a prop the client caches.
type OnceProp struct {
	Prop      string `json:"prop"`
	ExpiresAt *int64 `json:"expiresAt"`
}

// state is the per-request state shared by the middleware and the helpers.
type state struct {
	in *Inertia

	mu             sync.Mutex
	shared         []entry
	viewData       map[string]any
	flash          map[string]any
	errors         map[string]any
	incoming       Flashed
	hasIncoming    bool
	consumed       bool
	encryptHistory bool
	clearHistory   bool
	bigInts        bool
	wroteHeader    bool
}

type stateKey struct{}

func fromRequest(r *http.Request) *state {
	st, _ := r.Context().Value(stateKey{}).(*state)
	return st
}

var errNoMiddleware = errors.New("inertia: request did not pass through Inertia middleware")

// Component is implemented by any value whose Component method returns a
// component definition. Construct one with Comp.
//
//	type ShowUser struct {
//		User  User                 `json:"user"`
//		Posts inertia.Prop[[]Post] `json:"posts"`
//	}
//
//	func (p ShowUser) Component() inertia.Component {
//		return inertia.Comp("Users/Show", p)
//	}
type Component interface {
	Component() Component
}

// Comp returns a Component that renders the page component name with props.
// props may be nil, Props, a map with string keys, or a struct whose exported fields
// become props, named by their json tags. Fields may hold plain values, Props,
// or structs with Prop fields.
func Comp(name string, props any) Component {
	return component{name, props}
}

type component struct {
	name  string
	props any
}

func (c component) Component() Component { return c }

// Info returns the name and props of a Component.
// It returns an empty name when c does not resolve to a component made with Comp.
func Info(c Component) (name string, props any) {
	cc, _ := resolve(c)
	return cc.name, cc.props
}

// maxComponentDepth limits how many Component methods resolve follows, so a
// Component method that returns its receiver fails instead of looping forever.
const maxComponentDepth = 100

// resolve follows Component methods to the component definition.
func resolve(c Component) (component, error) {
	start := c
	for range maxComponentDepth {
		if c == nil {
			return component{}, errors.New("inertia: Component is nil")
		}
		if cc, ok := c.(component); ok {
			if cc.name == "" {
				return component{}, errors.New("inertia: Component has no name")
			}
			return cc, nil
		}
		c = c.Component()
	}
	return component{}, fmt.Errorf("inertia: Component of %T does not resolve to inertia.Comp", start)
}

func toProps(v any) (Props, error) {
	switch p := v.(type) {
	case nil:
		return nil, nil
	case Props:
		return p, nil
	case map[string]any:
		return p, nil
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Map && rv.Type().Key().Kind() == reflect.String {
		props := make(Props, rv.Len())
		for it := rv.MapRange(); it.Next(); {
			props[it.Key().String()] = it.Value().Interface()
		}
		return props, nil
	}
	return structProps(v)
}

// Render renders the page component c.
// Shared props are included, and a page prop replaces a shared prop of the same name.
//
// Render returns an error without writing a response if the request did not
// pass through Middleware or a prop fails; pass it to HandleError.
func Render(w http.ResponseWriter, r *http.Request, c Component) error {
	return RenderStatus(w, r, http.StatusOK, c)
}

// RenderStatus renders the page component c with a status code.
func RenderStatus(w http.ResponseWriter, r *http.Request, status int, c Component) error {
	st := fromRequest(r)
	if st == nil {
		return errNoMiddleware
	}
	cc, err := resolve(c)
	if err != nil {
		return err
	}
	props, err := toProps(cc.props)
	if err != nil {
		return err
	}
	return st.in.render(w, r, st, status, cc.name, props)
}

// Handler returns a handler that renders the page component c.
// Errors are passed to HandleError.
func Handler(c Component) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := Render(w, r, c); err != nil {
			HandleError(w, r, err)
		}
	})
}

func (in *Inertia) version(r *http.Request) string {
	if in.cfg.Version == nil {
		return ""
	}
	return in.cfg.Version(r)
}

func (in *Inertia) render(w http.ResponseWriter, r *http.Request, st *state, status int, component string, props Props) error {
	page, err := in.buildPage(r, st, component, props)
	if err != nil {
		return err
	}
	if IsInertia(r) {
		b, err := in.marshalPage(page)
		if err != nil {
			return err
		}
		st.delivered(r)
		h := w.Header()
		h.Set("X-Inertia", "true")
		h.Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(status)
		_, err = w.Write(b)
		return err
	}

	root, err := in.root(r, st, page)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := in.cfg.Templates.Render(&buf, in.cfg.RootView(root)); err != nil {
		return err
	}
	st.delivered(r)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, err = buf.WriteTo(w)
	return err
}

func (in *Inertia) root(r *http.Request, st *state, page *PageObject) (Root, error) {
	b, err := in.marshalPage(page)
	if err != nil {
		return Root{}, err
	}
	st.mu.Lock()
	data := st.viewData
	st.mu.Unlock()
	if data == nil {
		data = map[string]any{}
	}
	root := Root{
		Component: page.Component,
		Props:     page.Props,
		URL:       page.URL,
		Version:   page.Version,
		Data:      data,
	}
	if in.cfg.SSR != nil {
		head, body, err := in.cfg.SSR.render(r.Context(), b)
		if err == nil {
			root.Head, root.Body = head, body
			return root, nil
		}
		in.reportError(r, fmt.Errorf("inertia: ssr: %w", err))
	}
	// Escape <, > and & so the page cannot close the script element, whichever
	// encoder produced it.
	var escaped bytes.Buffer
	json.HTMLEscape(&escaped, b)
	id := template.HTMLEscapeString(in.cfg.RootID)
	root.Body = template.HTML(fmt.Sprintf(
		`<script data-page="%s" type="application/json">%s</script><div id="%s"></div>`,
		id, escaped.Bytes(), id,
	))
	return root, nil
}

// marshalPage encodes the page with Config.JSONMarshal.
func (in *Inertia) marshalPage(page *PageObject) ([]byte, error) {
	b, err := in.cfg.JSONMarshal(page)
	if err != nil {
		return nil, fmt.Errorf("inertia: encode page: %w", err)
	}
	return b, nil
}

// IsInertia reports whether r is an Inertia visit.
func IsInertia(r *http.Request) bool {
	return r.Header.Get("X-Inertia") != ""
}

// IsPrefetch reports whether r is a prefetch request.
func IsPrefetch(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Purpose"), "prefetch") ||
		strings.EqualFold(r.Header.Get("Sec-Purpose"), "prefetch")
}

// Share shares a prop with the page rendered for r, as Config.Share does.
// Call it from middleware or a handler. Dotted keys merge into shared objects.
func Share(r *http.Request, key string, value any) {
	if st := fromRequest(r); st != nil {
		st.mu.Lock()
		st.shared = append(st.shared, entry{path: key, value: value})
		st.mu.Unlock()
	}
}

// ViewData passes a value to the root view's Data without sending it as a prop.
func ViewData(r *http.Request, key string, value any) {
	if st := fromRequest(r); st != nil {
		st.mu.Lock()
		if st.viewData == nil {
			st.viewData = map[string]any{}
		}
		st.viewData[key] = value
		st.mu.Unlock()
	}
}

// Flash sets flash data delivered in the page's flash field, either on the
// page rendered for r or, after a redirect, on the next page.
// The value may be anything that encodes to JSON.
// Carrying it across a redirect requires Config.Flash.
func Flash(r *http.Request, key string, value any) {
	if st := fromRequest(r); st != nil {
		st.mu.Lock()
		if st.flash == nil {
			st.flash = map[string]any{}
		}
		st.flash[key] = value
		st.mu.Unlock()
	}
}

// EncryptHistory encrypts the page in the browser's history state.
// Pass false to opt a page out when Config.EncryptHistory is set.
func EncryptHistory(r *http.Request, encrypt ...bool) {
	if st := fromRequest(r); st != nil {
		st.mu.Lock()
		st.encryptHistory = len(encrypt) == 0 || encrypt[0]
		st.mu.Unlock()
	}
}

// ClearHistory discards the client's history encryption key, so previously
// visited pages can no longer be restored. Call it when logging a user out.
func ClearHistory(r *http.Request) {
	if st := fromRequest(r); st != nil {
		st.mu.Lock()
		st.clearHistory = true
		st.mu.Unlock()
	}
}

// PreserveBigIntegers sends large integers as BigInt values for this page.
// Pass false to opt a page out when Config.PreserveBigIntegers is set.
func PreserveBigIntegers(r *http.Request, preserve ...bool) {
	if st := fromRequest(r); st != nil {
		st.mu.Lock()
		st.bigInts = len(preserve) == 0 || preserve[0]
		st.mu.Unlock()
	}
}

// Location redirects to url with a full page visit. Use it for external URLs,
// which an Inertia visit cannot follow.
func Location(w http.ResponseWriter, r *http.Request, url string) {
	if IsInertia(r) {
		w.Header().Set("X-Inertia-Location", url)
		w.WriteHeader(http.StatusConflict)
		return
	}
	http.Redirect(w, r, url, http.StatusFound)
}

// Back redirects to the previous page, or to "/" when the request has no referer.
func Back(w http.ResponseWriter, r *http.Request) {
	url := r.Referer()
	if url == "" {
		url = "/"
	}
	http.Redirect(w, r, url, http.StatusFound)
}

// requestURL returns the page URL: the path and query the client requested,
// before any prefix was stripped by http.StripPrefix.
func requestURL(r *http.Request) string {
	if r.RequestURI != "" && !strings.Contains(r.RequestURI, "://") {
		return r.RequestURI
	}
	return r.URL.RequestURI()
}
