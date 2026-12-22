package main

import (
	"embed"
	"log"
	"net/http"
	"strings"

	"steel/internal/agent"
	"steel/internal/appdir"
	"steel/internal/git"
	"steel/internal/shellenv"
	"steel/internal/store"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Embed the production Vite bundle directly into the app binary.
//go:embed all:frontend/dist
var assets embed.FS

func main() {
	// Must run before any CLI lookup so Finder-launched macOS builds can find claude, codex, git, and gh.
	shellenv.ImportLoginPath()

	paths, err := appdir.Init()
	if err != nil {
		log.Fatalf("initialize steel home: %v", err)
	}

	st, err := store.Open(paths.DBPath)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}

	runner := agent.NewRunner(st)
	defer runner.CancelAll()

	gitSvc := git.NewService(st)

	app := application.New(application.Options{
		Name:        "steel",
		Description: "Steel project harness",
		Services: []application.Service{
			application.NewService(st),
			application.NewService(runner),
			application.NewService(gitSvc),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
			Middleware: func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if strings.HasPrefix(req.URL.Path, "/chat-assets/") {
						rest := strings.TrimPrefix(req.URL.Path, "/chat-assets/")
						parts := strings.SplitN(rest, "/", 2)
						if len(parts) == 2 {
							if absPath, err := st.ResolveChatAttachmentPath(parts[0], parts[1]); err == nil {
								if mime := store.ModelMIME(absPath); mime != "" {
									w.Header().Set("Content-Type", mime)
									w.Header().Set("X-Content-Type-Options", "nosniff")
								}
								w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
								http.ServeFile(w, req, absPath)
								return
							}
						}
						http.NotFound(w, req)
						return
					}
					next.ServeHTTP(w, req)
				})
			},
		},
	})

	agent.BindEmitter(runner, func(ev agent.StreamEvent) {
		app.Event.Emit(agent.StreamEventName, ev)
	})

	app.Window.NewWithOptions(application.WebviewWindowOptions{
		Title:     "Steel",
		Width:     1000,
		Height:    618,
		Frameless: true, // Custom titlebar is rendered in Titlebar.svelte; keeps native shadow and resize borders.
		// Match Tailwind zinc-900 (#18181b) to prevent a white flash before WebView2 paints.
		BackgroundColour: application.NewRGB(24, 24, 27),
		URL:              "/",
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
