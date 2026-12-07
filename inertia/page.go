package inertia

import (
	"fmt"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
)

type entry struct {
	path  string
	value any
}

// buildPage merges, filters and resolves props into the page object.
func (in *Inertia) buildPage(r *http.Request, st *state, component string, props Props) (*PageObject, error) {
	st.mu.Lock()
	shared := slices.Clone(st.shared)
	flash := st.flash
	pageErrors := st.errors
	incoming := st.incoming
	encrypt := st.encryptHistory
	clear := st.clearHistory
	bigInts := st.bigInts
	st.mu.Unlock()

	page := &PageObject{
		Component:           component,
		URL:                 requestURL(r),
		Version:             in.version(r),
		EncryptHistory:      encrypt,
		ClearHistory:        clear,
		PreserveBigIntegers: bigInts,
	}

	// Page props replace shared props of the same name and anything nested in them.
	keys := make([]string, 0, len(props))
	for k := range props {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	entries := make([]entry, 0, len(shared)+len(props)+1)
	for _, e := range shared {
		if !slices.ContainsFunc(keys, func(k string) bool { return covers(k, e.path) }) {
			entries = append(entries, e)
		}
	}
	for _, e := range entries {
		top, _, _ := strings.Cut(e.path, ".")
		if !slices.Contains(page.SharedProps, top) {
			page.SharedProps = append(page.SharedProps, top)
		}
	}
	for _, k := range keys {
		entries = append(entries, entry{path: k, value: props[k]})
	}
	expanded := make([]entry, 0, len(entries))
	visiting := map[uintptr]bool{}
	for _, e := range entries {
		var err error
		if expanded, err = expand(expanded, e, visiting); err != nil {
			return nil, err
		}
	}
	entries = expanded

	// Validation errors are always sent.
	errs := map[string]any{}
	for k, v := range incoming.Errors {
		errs[k] = v
	}
	for k, v := range pageErrors {
		errs[k] = v
	}
	if !slices.ContainsFunc(entries, func(e entry) bool { return e.path == "errors" }) {
		entries = append(entries, entry{path: "errors", value: Always(errs)})
	}

	partial := IsInertia(r) && r.Header.Get("X-Inertia-Partial-Component") == component
	only := splitHeader(r.Header.Get("X-Inertia-Partial-Data"))
	except := splitHeader(r.Header.Get("X-Inertia-Partial-Except"))
	reset := splitHeader(r.Header.Get("X-Inertia-Reset"))
	loadedOnce := splitHeader(r.Header.Get("X-Inertia-Except-Once-Props"))
	prependIntent := r.Header.Get("X-Inertia-Infinite-Scroll-Merge-Intent") == "prepend"

	type pending struct {
		path  string
		order int
		prop  *prop
	}
	type ordered struct {
		entry
		order int
	}
	var resolved []ordered
	var lazy []pending
	for i, e := range entries {
		var p *prop
		if pv, ok := e.value.(propValue); ok {
			if p = pv.inertiaProp(); p == nil {
				e.value = nil
			}
		} else if fn, ok := asFunc(e.value); ok {
			p = &prop{fn: fn, kind: kindLazy}
		}
		if p == nil {
			if partial && !included(e.path, only, except) {
				continue
			}
			resolved = append(resolved, ordered{e, i})
			continue
		}

		switch {
		case p.kind == kindAlways:
		case partial:
			if !included(e.path, only, except) {
				continue
			}
		case p.kind == kindOptional:
			continue
		case p.kind == kindDefer:
			if page.DeferredProps == nil {
				page.DeferredProps = map[string][]string{}
			}
			page.DeferredProps[p.group] = append(page.DeferredProps[p.group], e.path)
			continue
		}

		if p.once {
			key := p.onceKey
			if key == "" {
				key = e.path
			}
			if page.OnceProps == nil {
				page.OnceProps = map[string]OnceProp{}
			}
			page.OnceProps[key] = OnceProp{Prop: e.path, ExpiresAt: p.expiry()}
			requested := partial && slices.ContainsFunc(only, func(k string) bool { return covers(k, e.path) })
			if slices.Contains(loadedOnce, key) && !p.fresh && !requested {
				continue
			}
		}

		if p.merge != mergeNone && !slices.Contains(reset, e.path) {
			path := e.path
			if p.mergePath != "" {
				path += "." + p.mergePath
			}
			switch p.merge {
			case mergeAppend:
				page.MergeProps = append(page.MergeProps, path)
			case mergePrepend:
				page.PrependProps = append(page.PrependProps, path)
			case mergeDeep:
				page.DeepMergeProps = append(page.DeepMergeProps, path)
			}
			for _, key := range p.matchOn {
				page.MatchPropsOn = append(page.MatchPropsOn, path+"."+key)
			}
		}
		lazy = append(lazy, pending{e.path, i, p})
	}

	// Resolve props concurrently.
	values := make([]any, len(lazy))
	errs2 := make([]error, len(lazy))
	var wg sync.WaitGroup
	for i, l := range lazy {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A panic outside the handler's goroutine would crash the server.
			defer func() {
				if v := recover(); v != nil {
					errs2[i] = fmt.Errorf("panic: %v\n%s", v, debug.Stack())
				}
			}()
			values[i], errs2[i] = l.prop.resolve(r.Context())
		}()
	}
	wg.Wait()
	for i, l := range lazy {
		if err := errs2[i]; err != nil {
			if l.prop.rescue {
				page.RescuedProps = append(page.RescuedProps, l.path)
				in.reportError(r, fmt.Errorf("inertia: prop %q: %w", l.path, err))
				continue
			}
			return nil, fmt.Errorf("inertia: prop %q: %w", l.path, err)
		}
		value := values[i]
		if sv, ok := value.(scrollValue); ok {
			meta := sv.meta
			meta.Reset = slices.Contains(reset, l.path)
			if page.ScrollProps == nil {
				page.ScrollProps = map[string]ScrollMeta{}
			}
			page.ScrollProps[l.path] = meta
			if !slices.Contains(reset, l.path) {
				if prependIntent {
					page.PrependProps = append(page.PrependProps, l.path+".data")
				} else {
					page.MergeProps = append(page.MergeProps, l.path+".data")
				}
			}
			value = map[string]any{"data": sv.data}
		}
		resolved = append(resolved, ordered{entry{l.path, value}, l.order})
	}
	// Keep the original order so later entries win over earlier ones.
	slices.SortFunc(resolved, func(a, b ordered) int { return a.order - b.order })

	page.Props = map[string]any{}
	for _, e := range resolved {
		setPath(page.Props, e.path, e.value)
	}
	if page.PreserveBigIntegers {
		props, err := preserveBigIntegers(in.cfg.JSONMarshal, page.Props)
		if err != nil {
			return nil, err
		}
		page.Props = props
	}

	// Deliver flash data on real page visits, not prefetches.
	if !IsPrefetch(r) {
		merged := map[string]any{}
		for k, v := range incoming.Flash {
			merged[k] = v
		}
		for k, v := range flash {
			merged[k] = v
		}
		if len(merged) > 0 {
			page.Flash = merged
		}
	}
	return page, nil
}

// delivered marks the flash data and errors on a page as delivered, so they
// are not stored for the next request. Call it only once the page is encoded
// and about to be written, so a failed render keeps them.
func (st *state) delivered(r *http.Request) {
	if IsPrefetch(r) {
		return
	}
	st.mu.Lock()
	st.consumed = true
	st.flash = nil
	st.errors = nil
	st.mu.Unlock()
}

func (p *prop) expiry() *int64 {
	switch {
	case !p.expiresAt.IsZero():
		ms := p.expiresAt.UnixMilli()
		return &ms
	case p.ttl > 0:
		ms := nowFunc().Add(p.ttl).UnixMilli()
		return &ms
	}
	return nil
}

// covers reports whether key names path or one of its parents.
func covers(key, path string) bool {
	return key == path || strings.HasPrefix(path, key+".")
}

// included reports whether a partial reload includes path.
func included(path string, only, except []string) bool {
	if len(only) > 0 && !slices.ContainsFunc(only, func(k string) bool {
		return covers(k, path) || covers(path, k)
	}) {
		return false
	}
	return !slices.ContainsFunc(except, func(k string) bool { return covers(k, path) })
}

func splitHeader(v string) []string {
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// setPath sets a dotted path in m, creating nested maps as needed.
// Existing maps along the path are copied rather than modified.
func setPath(m map[string]any, path string, value any) {
	key, rest, nested := strings.Cut(path, ".")
	if !nested {
		m[key] = value
		return
	}
	child := map[string]any{}
	if existing, ok := m[key].(map[string]any); ok {
		for k, v := range existing {
			child[k] = v
		}
	} else if existing, ok := m[key].(Props); ok {
		for k, v := range existing {
			child[k] = v
		}
	}
	setPath(child, rest, value)
	m[key] = child
}
