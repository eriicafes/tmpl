package inertia

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
)

// Flashed holds flash data and validation errors carried across a redirect.
type Flashed struct {
	Flash  map[string]any `json:"flash,omitempty"`
	Errors map[string]any `json:"errors,omitempty"`
}

// FlashStore stores Flashed data between requests.
// Its methods match httpx's session.FlashCookie, so
// session.NewFlashCookie[inertia.Flashed](...) satisfies it.
type FlashStore interface {
	// Peek reads the stored data without deleting it.
	Peek(r *http.Request) (Flashed, error)
	// Get reads the stored data and deletes it from the response.
	Get(w http.ResponseWriter, r *http.Request) (Flashed, error)
	// Set stores data in the response.
	Set(w http.ResponseWriter, data Flashed, options ...func(*http.Cookie)) error
}

// Middleware handles the Inertia protocol for next.
//
// It answers stale asset versions with a full page reload, converts 302
// redirects after PUT, PATCH and DELETE requests into 303, runs Config.Share,
// and carries flash data and validation errors across redirects.
// Render and the other helpers work only on requests that pass through it.
func (in *Inertia) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "X-Inertia")

		if r.Method == http.MethodGet && IsInertia(r) {
			if version := in.version(r); r.Header.Get("X-Inertia-Version") != version {
				// Flash data is kept for the reloaded page.
				w.Header().Set("X-Inertia-Location", requestURL(r))
				w.Header().Set("X-Inertia-Version", version)
				w.WriteHeader(http.StatusConflict)
				return
			}
		}

		st := &state{
			in:             in,
			encryptHistory: in.cfg.EncryptHistory,
			bigInts:        in.cfg.PreserveBigIntegers,
		}
		if in.cfg.Flash != nil {
			if f, err := in.cfg.Flash.Peek(r); err == nil {
				st.incoming, st.hasIncoming = f, true
			}
		}
		r = r.WithContext(context.WithValue(r.Context(), stateKey{}, st))
		rw := &responseWriter{ResponseWriter: w, r: r, st: st}
		defer rw.finish()

		if in.cfg.Share != nil {
			props, err := in.cfg.Share(r)
			if err != nil {
				HandleError(rw, r, err)
				return
			}
			keys := make([]string, 0, len(props))
			for k := range props {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			shared := make([]entry, 0, len(keys))
			for _, k := range keys {
				shared = append(shared, entry{path: k, value: props[k]})
			}
			st.mu.Lock()
			st.shared = append(shared, st.shared...)
			st.mu.Unlock()
		}
		next.ServeHTTP(rw, r)
	})
}

type responseWriter struct {
	http.ResponseWriter
	r        *http.Request
	st       *state
	wrote    bool
	finished bool
}

func (rw *responseWriter) WriteHeader(code int) {
	if rw.wrote {
		rw.ResponseWriter.WriteHeader(code)
		return
	}
	rw.wrote = true
	rw.st.mu.Lock()
	rw.st.wroteHeader = true
	rw.st.mu.Unlock()

	r := rw.r
	if code == http.StatusFound {
		switch r.Method {
		case http.MethodPut, http.MethodPatch, http.MethodDelete, "QUERY":
			code = http.StatusSeeOther
		}
	}
	h := rw.Header()
	if isRedirect(code) && IsInertia(r) && !IsPrefetch(r) {
		if loc := h.Get("Location"); strings.Contains(loc, "#") {
			// An Inertia visit cannot see the fragment of a followed redirect.
			h.Del("Location")
			h.Set("X-Inertia-Redirect", loc)
			code = http.StatusConflict
		}
	}
	rw.persistFlash()
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	if !rw.wrote {
		rw.WriteHeader(http.StatusOK)
	}
	return rw.ResponseWriter.Write(b)
}

func (rw *responseWriter) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

func (rw *responseWriter) Flush() {
	if !rw.wrote {
		rw.WriteHeader(http.StatusOK)
	}
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := rw.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, errors.New("inertia: response writer does not support hijacking")
}

// finish persists flash data when the handler wrote no response.
func (rw *responseWriter) finish() {
	if !rw.wrote {
		rw.persistFlash()
	}
}

// persistFlash saves flash data and errors that were not delivered on a page,
// or deletes incoming data that a rendered page delivered.
func (rw *responseWriter) persistFlash() {
	if rw.finished {
		return
	}
	rw.finished = true
	if IsPrefetch(rw.r) {
		return
	}
	st := rw.st
	st.mu.Lock()
	out := Flashed{Flash: st.flash, Errors: st.errors}
	consumed, hasIncoming := st.consumed, st.hasIncoming
	st.mu.Unlock()

	store := st.in.cfg.Flash
	if store == nil {
		if len(out.Flash) > 0 {
			st.in.reportError(rw.r, errors.New("inertia: flash data dropped because Config.Flash is nil"))
		}
		return
	}
	if len(out.Flash) > 0 || len(out.Errors) > 0 {
		if err := store.Set(rw.ResponseWriter, out); err != nil {
			st.in.reportError(rw.r, fmt.Errorf("inertia: store flash: %w", err))
		}
		return
	}
	if hasIncoming && consumed {
		store.Get(rw.ResponseWriter, rw.r)
	}
}

func isRedirect(code int) bool {
	switch code {
	case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther,
		http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
		return true
	}
	return false
}
