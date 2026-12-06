package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/primodevstudio/hookyard/internal/queue"
	"github.com/primodevstudio/hookyard/internal/server"
	"github.com/primodevstudio/hookyard/internal/store"
	"github.com/primodevstudio/hookyard/internal/tunnel"
	"github.com/primodevstudio/hookyard/web"
)

var version = "dev"

const usage = `hookyard: a self-hosted webhook inbox

Usage:
  hookyard serve  [flags]                       run the server and dashboard
  hookyard listen <endpoint> --forward <url>    forward an endpoint to a local URL
  hookyard version

Run "hookyard <command> -h" for the flags of a command. Every serve flag can
also be set with an environment variable, e.g. HOOKYARD_TOKEN or HOOKYARD_DEMO.
PORT is used when neither -addr nor HOOKYARD_ADDR is set.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Print(usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(ctx, os.Args[2:])
	case "listen":
		err = listen(ctx, os.Args[2:])
	case "version", "--version":
		fmt.Println(version)
	case "-h", "--help", "help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func serve(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fl.String("addr", env("HOOKYARD_ADDR", ":"+env("PORT", "8080")), "listen address")
	dbPath := fl.String("db", env("HOOKYARD_DB", "hookyard.db"), "SQLite database file")
	token := fl.String("token", env("HOOKYARD_TOKEN", ""), "API token for the dashboard and CLI (strongly recommended)")
	public := fl.String("public-url", env("HOOKYARD_PUBLIC_URL", ""), "public base URL shown for endpoints")
	trustProxy := fl.Bool("trust-proxy", env("HOOKYARD_TRUST_PROXY", "") == "true", "read client IPs from X-Forwarded-For")
	demo := fl.Bool("demo", env("HOOKYARD_DEMO", "") == "true", "public demo: reset data on start and nightly, no forwarding to other servers")
	fl.Parse(args)

	log := slog.New(slog.NewTextHandler(os.Stdout, nil))

	if *demo {
		if *token == "" {
			*token = "demo"
		}
		if err := wipeDatabase(*dbPath); err != nil {
			return fmt.Errorf("demo reset: %w", err)
		}
	}

	st, err := store.Open(*dbPath)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer st.Close()

	srv := server.New(st)
	srv.Token = *token
	srv.PublicURL = *public
	srv.TrustProxy = *trustProxy
	srv.Demo = *demo
	srv.Log = log
	if dist, err := fs.Sub(web.Dist, "dist"); err == nil {
		srv.Dashboard = dist
	}

	worker := queue.NewWorker(st)
	worker.Log = log
	go worker.Run(ctx)
	go srv.Prune(ctx, time.Hour)

	if *demo {
		if err := seedDemo(ctx, st, srv); err != nil {
			return fmt.Errorf("demo data: %w", err)
		}
		// Exit at the nightly reset time; the host restarts the process,
		// which reloads the demo data.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, nextReset(time.Now().UTC()))
		defer cancel()
		log.Info("demo mode: data resets at 03:00 UTC", "token", *token)
	}

	if *token == "" {
		log.Warn("no token set: anyone who can reach this server can read captured webhooks. Set HOOKYARD_TOKEN.")
	}

	httpSrv := &http.Server{Addr: *addr, Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdown)
	}()

	log.Info("hookyard listening", "addr", *addr, "version", version)
	if err := httpSrv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func listen(ctx context.Context, args []string) error {
	fl := flag.NewFlagSet("listen", flag.ExitOnError)
	forward := fl.String("forward", "http://localhost:3000/webhooks", "local URL to forward to")
	serverURL := fl.String("server", env("HOOKYARD_SERVER", "http://localhost:8080"), "Hookyard server URL")
	token := fl.String("token", env("HOOKYARD_TOKEN", ""), "API token")
	name := fl.String("name", hostname(), "name shown in the dashboard for this tunnel")
	fl.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: hookyard listen <endpoint-slug> [flags]")
		fl.PrintDefaults()
	}

	// Allow the slug before or after the flags.
	var slug string
	if len(args) > 0 && args[0] != "" && args[0][0] != '-' {
		slug, args = args[0], args[1:]
	}
	fl.Parse(args)
	if slug == "" {
		slug = fl.Arg(0)
	}
	if slug == "" {
		fl.Usage()
		os.Exit(2)
	}

	fmt.Printf("Connecting to %s\n", *serverURL)
	c := &tunnel.Client{Server: *serverURL, Token: *token, Slug: slug, Forward: *forward, Name: *name, Out: os.Stdout}
	return c.Run(ctx)
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil {
		return "cli"
	}
	return h
}
