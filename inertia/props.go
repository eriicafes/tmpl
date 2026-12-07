package inertia

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// Props maps prop names to values. A value may be anything that encodes to
// JSON, a Prop, a struct with Prop fields, or a function of the form
// func(context.Context) (T, error), which is evaluated lazily.
//
// Keys containing dots set nested props, so "auth.user" becomes user inside auth.
type Props map[string]any

type propKind int

const (
	kindValue propKind = iota
	kindLazy
	kindOptional
	kindDefer
	kindAlways
)

type mergeMode int

const (
	mergeNone mergeMode = iota
	mergeAppend
	mergePrepend
	mergeDeep
)

// Prop wraps a prop value of type T to control when it is evaluated and how the
// client updates it. Create one with Lazy, Optional, Defer, Always, Merge,
// DeepMerge, Once or Scroll, then chain methods to combine behaviors.
//
// A Prop is resolved when it is a prop, or a field of a struct that is a prop
// or a page, at any depth. Elsewhere, such as in a slice or a nested Props map,
// it fails to encode. The zero Prop is sent as null.
type Prop[T any] struct {
	p *prop
}

// propValue is implemented by Prop[T] for every T.
type propValue interface {
	inertiaProp() *prop
}

func (p Prop[T]) inertiaProp() *prop { return p.p }

// MarshalJSON encodes the zero Prop as null and fails for any other Prop,
// since Props are resolved by Render rather than encoded.
func (p Prop[T]) MarshalJSON() ([]byte, error) {
	if p.p == nil {
		return []byte("null"), nil
	}
	return nil, errors.New("inertia: Prop must be a prop or a field of a struct prop")
}

// with returns a copy of the prop with f applied, so chaining never changes
// the receiver.
func (p Prop[T]) with(f func(*prop)) Prop[T] {
	cp := prop{}
	if p.p != nil {
		cp = *p.p
		cp.matchOn = slices.Clone(cp.matchOn)
	}
	f(&cp)
	return Prop[T]{&cp}
}

// prop holds a Prop's value and behavior.
type prop struct {
	value any
	fn    func(context.Context) (any, error)

	kind   propKind
	group  string
	rescue bool

	merge     mergeMode
	mergePath string
	matchOn   []string

	once      bool
	onceKey   string
	expiresAt time.Time
	ttl       time.Duration
	fresh     bool

	scroll bool
}

// Lazy returns a prop that is evaluated only when the response includes it.
// A plain func(context.Context) (T, error) in Props is lazy too.
//
// Prop functions run after the handler calls Render, concurrently with each
// other, and receive the request's context.
func Lazy[T any](fn func(context.Context) (T, error)) Prop[T] {
	return Prop[T]{&prop{fn: erase(fn), kind: kindLazy}}
}

// Optional returns a prop that is sent only when a partial reload requests it.
func Optional[T any](fn func(context.Context) (T, error)) Prop[T] {
	return Prop[T]{&prop{fn: erase(fn), kind: kindOptional}}
}

// Defer returns a prop that is left out of the first response and fetched by
// the client right after the page mounts. Props in the same group are fetched
// in one request; group defaults to "default".
func Defer[T any](fn func(context.Context) (T, error), group ...string) Prop[T] {
	g := "default"
	if len(group) > 0 && group[0] != "" {
		g = group[0]
	}
	return Prop[T]{&prop{fn: erase(fn), kind: kindDefer, group: g}}
}

// Value returns a prop holding value, to chain methods on.
// A value of the form func(context.Context) (T, error) is evaluated lazily,
// as with Lazy.
func Value[T any](value T) Prop[T] {
	if fn, ok := asFunc(any(value)); ok {
		return Prop[T]{&prop{fn: fn, kind: kindLazy}}
	}
	return Prop[T]{&prop{value: value}}
}

// Always returns a prop that is included in every response, even partial
// reloads that did not request it. A prop function is evaluated lazily.
func Always[T any](value T) Prop[T] {
	return Value(value).Always()
}

// Merge returns a prop whose value is appended to the existing value on the client.
func Merge[T any](value T) Prop[T] {
	return Value(value).Merge()
}

// DeepMerge returns a prop whose value is merged at every depth on the client.
func DeepMerge[T any](value T) Prop[T] {
	return Value(value).DeepMerge()
}

// Once returns a prop that the client resolves once and caches across visits.
func Once[T any](value T) Prop[T] {
	return Value(value).Once()
}

// ScrollMeta describes the pagination state of a Scroll prop.
type ScrollMeta struct {
	// PageName is the query parameter that holds the page, such as "page".
	PageName string `json:"pageName"`
	// CurrentPage, PreviousPage and NextPage are page numbers or cursors.
	// A nil PreviousPage or NextPage means there is no such page.
	CurrentPage  any `json:"currentPage"`
	PreviousPage any `json:"previousPage"`
	NextPage     any `json:"nextPage"`
	// Reset is set by Inertia when the client asked to reset the prop.
	Reset bool `json:"reset"`
}

type scrollValue struct {
	data any
	meta ScrollMeta
}

// Scroll returns a prop for Inertia's InfiniteScroll component.
// The page receives {"data": items}, and new pages merge into data.
func Scroll[T any](fn func(context.Context) (T, ScrollMeta, error)) Prop[T] {
	return Prop[T]{&prop{
		kind:   kindLazy,
		scroll: true,
		fn: func(ctx context.Context) (any, error) {
			items, meta, err := fn(ctx)
			if err != nil {
				return nil, err
			}
			if meta.PageName == "" {
				meta.PageName = "page"
			}
			return scrollValue{items, meta}, nil
		},
	}}
}

var nowFunc = time.Now

// Merge appends the prop's value to the existing value on the client.
func (p Prop[T]) Merge() Prop[T] {
	return p.with(func(p *prop) {
		if p.merge == mergeNone || p.merge == mergeDeep {
			p.merge = mergeAppend
		}
	})
}

// Prepend puts the prop's new items before the existing ones on the client.
func (p Prop[T]) Prepend() Prop[T] {
	return p.with(func(p *prop) {
		p.merge = mergePrepend
	})
}

// DeepMerge merges the prop's value at every depth on the client.
func (p Prop[T]) DeepMerge() Prop[T] {
	return p.with(func(p *prop) {
		p.merge = mergeDeep
	})
}

// AppendAt merges only the list at path inside the prop, such as "data" for a paginator.
func (p Prop[T]) AppendAt(path string) Prop[T] {
	return p.with(func(p *prop) {
		if p.merge == mergeNone {
			p.merge = mergeAppend
		}
		p.mergePath = path
	})
}

// MatchOn replaces existing items whose key field matches instead of appending them.
func (p Prop[T]) MatchOn(keys ...string) Prop[T] {
	return p.with(func(p *prop) {
		if p.merge == mergeNone {
			p.merge = mergeAppend
		}
		p.matchOn = append(p.matchOn, keys...)
	})
}

// Always includes the prop in every response, even partial reloads that did
// not request it.
func (p Prop[T]) Always() Prop[T] {
	return p.with(func(p *prop) {
		p.kind = kindAlways
	})
}

// Rescue leaves the prop out instead of failing the page when it returns an error.
func (p Prop[T]) Rescue() Prop[T] {
	return p.with(func(p *prop) {
		p.rescue = true
	})
}

// Once makes the client resolve the prop once and cache it across visits.
func (p Prop[T]) Once() Prop[T] {
	return p.with(func(p *prop) {
		p.once = true
	})
}

// As sets the key the client caches a Once prop under. It defaults to the prop's name.
func (p Prop[T]) As(key string) Prop[T] {
	return p.with(func(p *prop) {
		p.once = true
		p.onceKey = key
	})
}

// For expires a Once prop after d.
func (p Prop[T]) For(d time.Duration) Prop[T] {
	return p.with(func(p *prop) {
		p.once = true
		p.ttl = d
	})
}

// Until expires a Once prop at t.
func (p Prop[T]) Until(t time.Time) Prop[T] {
	return p.with(func(p *prop) {
		p.once = true
		p.expiresAt = t
	})
}

// Fresh forces a Once prop to be sent again when condition is true.
func (p Prop[T]) Fresh(condition bool) Prop[T] {
	return p.with(func(p *prop) {
		p.once = true
		p.fresh = condition
	})
}

func (p *prop) resolve(ctx context.Context) (any, error) {
	if p.fn != nil {
		return p.fn(ctx)
	}
	return p.value, nil
}

func erase[T any](fn func(context.Context) (T, error)) func(context.Context) (any, error) {
	return func(ctx context.Context) (any, error) { return fn(ctx) }
}

var (
	contextType = reflect.TypeFor[context.Context]()
	errorType   = reflect.TypeFor[error]()
)

// asFunc reports whether v is a func(context.Context) (T, error) and returns it
// with its result type erased.
func asFunc(v any) (func(context.Context) (any, error), bool) {
	switch fn := v.(type) {
	case nil:
		return nil, false
	case func(context.Context) (any, error):
		return fn, true
	}
	rv := reflect.ValueOf(v)
	t := rv.Type()
	if t.Kind() != reflect.Func || rv.IsNil() || t.NumIn() != 1 || t.NumOut() != 2 ||
		t.In(0) != contextType || t.Out(1) != errorType {
		return nil, false
	}
	return func(ctx context.Context) (any, error) {
		out := rv.Call([]reflect.Value{reflect.ValueOf(ctx)})
		err, _ := out[1].Interface().(error)
		return out[0].Interface(), err
	}, true
}

// structProps converts a struct's fields to props using their json tags.
func structProps(v any) (Props, error) {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return Props{}, nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil, fmt.Errorf("inertia: props of type %T must be a map with string keys or a struct", v)
	}
	props := Props{}
	addStructFields(props, rv)
	return props, nil
}

// expand appends e to entries, splitting a struct with Prop fields into an
// entry per field so each Prop is resolved under its dotted path.
// visiting holds the pointers being expanded, to reject cyclic values.
func expand(entries []entry, e entry, visiting map[uintptr]bool) ([]entry, error) {
	rv := reflect.ValueOf(e.value)
	if !rv.IsValid() || !hasProps(rv.Type()) {
		return append(entries, e), nil
	}
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return append(entries, entry{e.path, nil}), nil
		}
		ptr := rv.Pointer()
		if visiting[ptr] {
			return nil, fmt.Errorf("inertia: prop %q: cyclic value of type %s", e.path, rv.Type())
		}
		visiting[ptr] = true
		defer delete(visiting, ptr)
		rv = rv.Elem()
	}
	fields := Props{}
	addStructFields(fields, rv)
	if len(fields) == 0 {
		return append(entries, entry{e.path, map[string]any{}}), nil
	}
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		var err error
		entries, err = expand(entries, entry{e.path + "." + k, fields[k]}, visiting)
		if err != nil {
			return nil, err
		}
	}
	return entries, nil
}

var (
	propValueType = reflect.TypeFor[propValue]()
	marshalerType = reflect.TypeFor[json.Marshaler]()
	propTypes     sync.Map // reflect.Type -> bool
)

// hasProps reports whether t is a struct, or a pointer to one, with Prop fields
// at any depth.
func hasProps(t reflect.Type) bool {
	if v, ok := propTypes.Load(t); ok {
		return v.(bool)
	}
	has := typeHasProps(t, map[reflect.Type]bool{})
	propTypes.Store(t, has)
	return has
}

func typeHasProps(t reflect.Type, seen map[reflect.Type]bool) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] || t.Implements(propValueType) ||
		t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType) {
		return false
	}
	seen[t] = true
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() && !f.Anonymous || f.Tag.Get("json") == "-" {
			continue
		}
		if f.Type.Implements(propValueType) || typeHasProps(f.Type, seen) {
			return true
		}
	}
	return false
}

func addStructFields(props Props, rv reflect.Value) {
	t := rv.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		fv := rv.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" && opts == "" {
			continue
		}
		if f.Anonymous && name == "" {
			ft := f.Type
			if ft.Kind() == reflect.Pointer {
				if fv.IsNil() {
					continue
				}
				fv, ft = fv.Elem(), ft.Elem()
			}
			if ft.Kind() == reflect.Struct {
				addStructFields(props, fv)
				continue
			}
		}
		if !f.IsExported() {
			continue
		}
		if name == "" {
			name = f.Name
		}
		if hasOpt(opts, "omitempty") && fv.IsZero() {
			continue
		}
		props[name] = fv.Interface()
	}
}

func hasOpt(opts, opt string) bool {
	for o := range strings.SplitSeq(opts, ",") {
		if o == opt {
			return true
		}
	}
	return false
}
