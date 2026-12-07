package inertia

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// Invalid stores validation errors and redirects back, so the previous page
// receives them in its errors prop. errs is a map from field name to a message
// or a list of messages, such as map[string]string or map[string][]string.
//
// When the request names an error bag with X-Inertia-Error-Bag, the errors are
// nested under the bag's name. Invalid requires Config.Flash.
func Invalid(w http.ResponseWriter, r *http.Request, errs any) error {
	st := fromRequest(r)
	if st == nil {
		return errNoMiddleware
	}
	if st.in.cfg.Flash == nil {
		return errors.New("inertia: Config.Flash is required to redirect with validation errors")
	}
	m, err := toMap(st.in.cfg.JSONMarshal, errs)
	if err != nil {
		return fmt.Errorf("inertia: encode validation errors: %w", err)
	}
	if bag := r.Header.Get("X-Inertia-Error-Bag"); bag != "" {
		m = map[string]any{bag: m}
	}
	st.mu.Lock()
	st.errors = m
	st.mu.Unlock()
	Back(w, r)
	return nil
}

func toMap(marshal func(any) ([]byte, error), v any) (map[string]any, error) {
	if m, ok := v.(map[string]any); ok {
		return m, nil
	}
	b, err := marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// HandleError responds to err. Its signature matches httpx's error handlers,
// so it can be passed to httpx.Fallback.
//
// The status code, message and data come from the error's StatusCode,
// Message and ErrorData methods when it has them, as httpx's httperrors do,
// and default to 500. Then:
//
//   - An error whose data has "details", returned from a request that is not
//     GET or HEAD, is treated as validation errors: they are passed to Invalid,
//     which redirects back.
//   - A request that expects JSON receives the error as JSON.
//   - When Config.ErrorPage is set, the page is rendered with an "error" prop
//     holding the status and message.
//   - Otherwise the message is sent as plain text.
//
// Server errors are reported with Config.ReportError, and their message is
// replaced with the status text.
func HandleError(w http.ResponseWriter, r *http.Request, err error) {
	if err == nil {
		return
	}
	st := fromRequest(r)
	report := func(err error) {
		if st != nil {
			st.in.reportError(r, err)
		}
	}

	status, message, data := parseError(err)
	if status >= 500 {
		report(err)
	}
	if st != nil {
		st.mu.Lock()
		wrote := st.wroteHeader
		st.mu.Unlock()
		if wrote {
			if status < 500 {
				report(err)
			}
			return
		}
	}

	if details, ok := data["details"]; ok && st != nil && st.in.cfg.Flash != nil &&
		r.Method != http.MethodGet && r.Method != http.MethodHead {
		if Invalid(w, r, details) == nil {
			return
		}
	}

	if !IsInertia(r) && strings.Contains(r.Header.Get("Accept"), "json") {
		body := map[string]any{}
		for k, v := range data {
			body[k] = v
		}
		if body["error"] == nil {
			body["error"] = message
		}
		marshal := json.Marshal
		if st != nil {
			marshal = st.in.cfg.JSONMarshal
		}
		b, err := marshal(body)
		if err != nil {
			report(fmt.Errorf("inertia: encode error response: %w", err))
			b, _ = json.Marshal(map[string]any{"error": message})
		}
		h := w.Header()
		h.Set("Content-Type", "application/json")
		h.Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(status)
		w.Write(append(b, '\n'))
		return
	}

	if st != nil && st.in.cfg.ErrorPage != "" {
		err := RenderStatus(w, r, status, Comp(st.in.cfg.ErrorPage, Props{
			"error": map[string]any{"status": status, "message": message},
		}))
		if err == nil {
			return
		}
		report(fmt.Errorf("inertia: render error page: %w", err))
	}
	http.Error(w, message, status)
}

func parseError(err error) (status int, message string, data map[string]any) {
	status = http.StatusInternalServerError
	var sc interface{ StatusCode() int }
	if errors.As(err, &sc) && sc.StatusCode() != 0 {
		status = sc.StatusCode()
	}
	var mc interface{ Message() string }
	if errors.As(err, &mc) {
		message = mc.Message()
	}
	var dc interface{ ErrorData() map[string]any }
	if errors.As(err, &dc) {
		data = dc.ErrorData()
	}
	if message == "" || status >= 500 {
		message = http.StatusText(status)
	}
	return status, message, data
}
