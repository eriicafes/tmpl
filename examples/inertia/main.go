package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/eriicafes/httpx"
	"github.com/eriicafes/httpx/httperrors"
	"github.com/eriicafes/httpx/session"
	"github.com/eriicafes/tmpl"
	"github.com/eriicafes/tmpl/inertia"
	"github.com/eriicafes/tmpl/vite"
)

type Post struct {
	ID    int    `json:"id"`
	Title string `json:"title"`
}

// store keeps posts in memory.
type store struct {
	mu    sync.Mutex
	posts []Post
}

// Count returns the number of posts.
func (s *store) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.posts)
}

// List returns the posts, newest first.
func (s *store) List() []Post {
	s.mu.Lock()
	list := append([]Post{}, s.posts...) // a nil slice would encode as null
	s.mu.Unlock()
	slices.Reverse(list)
	return list
}

// Create adds a post with title and returns it.
func (s *store) Create(title string) Post {
	s.mu.Lock()
	defer s.mu.Unlock()
	post := Post{ID: len(s.posts) + 1, Title: title}
	s.posts = append(s.posts, post)
	return post
}

func main() {
	dev := flag.Bool("dev", false, "development mode")
	flag.Parse()

	v, err := vite.New(vite.Config{Dev: *dev})
	if err != nil {
		log.Fatal(err)
	}
	templates := tmpl.New(os.DirFS("app")).Funcs(v.Funcs()).Load("app").MustParse()

	secret := []byte(os.Getenv("APP_KEY"))
	if len(secret) < 32 {
		secret = []byte("development-only-secret-key-32-bytes!")
	}
	flash, err := session.NewFlashCookie[inertia.Flashed](session.DefaultCookieOptions("inertia_flash",
		session.WithCookieSecret(session.Secret(secret)),
		session.WithCookieSecure(!*dev),
	))
	if err != nil {
		log.Fatal(err)
	}

	in := inertia.New(inertia.Config{
		Templates: templates,
		Version:   func(*http.Request) string { return v.Version() },
		ErrorPage: "Error",
		Flash:     flash,
		Share: func(r *http.Request) (inertia.Props, error) {
			return inertia.Props{"appName": "Tmpl Inertia"}, nil
		},
	})

	posts := &store{}
	mux := httpx.Fallback(http.NewServeMux(), inertia.HandleError)
	mux.Route("GET /{$}", home(posts))
	mux.Route("GET /posts", listPosts(posts))
	mux.Route("POST /posts", createPost(posts))
	mux.Handle("GET /about", inertia.Handler(inertia.Comp("About", nil)))
	// Serve Vite assets, and render the Error page for everything else.
	mux.Handle("/", v.ServePublic(httpx.Handler(mux, func(w http.ResponseWriter, r *http.Request) error {
		return httperrors.New("Not Found", http.StatusNotFound)
	})))

	csrf := http.NewCrossOriginProtection()
	log.Println("listening on http://localhost:8000")
	log.Fatal(http.ListenAndServe(":8000", csrf.Handler(in.Middleware(mux))))
}

func home(posts *store) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		return inertia.Render(w, r, inertia.Comp("Home", inertia.Props{
			"greeting": "Hello from Go",
			"stats": inertia.Defer(func(ctx context.Context) (map[string]int, error) {
				time.Sleep(500 * time.Millisecond) // simulate a slow query
				return map[string]int{"posts": posts.Count()}, nil
			}),
		}))
	}
}

func listPosts(posts *store) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		return inertia.Render(w, r, inertia.Comp("Posts", inertia.Props{"posts": posts.List()}))
	}
}

func createPost(posts *store) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		input, err := httpx.Read[struct {
			Title string `json:"title"`
		}](r)
		if err != nil {
			return httperrors.New(err.Error(), http.StatusBadRequest)
		}
		title := strings.TrimSpace(input.Title)
		if title == "" {
			return httperrors.New("Invalid input", http.StatusUnprocessableEntity, httperrors.Details{
				"title": "The title field is required.",
			})
		}
		post := posts.Create(title)
		inertia.Flash(r, "toast", "Created post #"+strconv.Itoa(post.ID))
		http.Redirect(w, r, "/posts", http.StatusFound)
		return nil
	}
}
