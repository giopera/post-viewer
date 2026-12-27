// Command post runs the backend of post-viewer (Poste Italiane compared with
// OpenStreetMap): the HTTP API and the worker.
//
//	post serve                     HTTP API on LISTEN_ADDR (default :8000)
//	post worker [--once]           job loop: reading of Poste's map, comparison, export
//	post worker crawl              read what is due from Poste's map now, then exit
//	post worker probe              ask Poste's map for a few places and print them
//	post worker couriers           read the lists of the couriers that are due
//	post worker hosts              look for the shops of the pickup points on OSM
//	post worker atp                import from All The Places what is missing
//	post worker osm-feed           register the OSM feed again and show its state
//	post worker conflate|export    rebuild the comparison / write a PBF snapshot now
//	post import LIST FILE.geojson  import a local file of All The Places (ufficio, cassetta, amazon, kipoint)
//	post healthcheck               exit 0 if the local API answers /healthz
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/giopera/post-viewer/backend/internal/api"
	"github.com/giopera/post-viewer/backend/internal/config"
	"github.com/giopera/post-viewer/backend/internal/conflate"
	"github.com/giopera/post-viewer/backend/internal/db"
	"github.com/giopera/post-viewer/backend/internal/export"
	"github.com/giopera/post-viewer/backend/internal/osmfeed"
	"github.com/giopera/post-viewer/backend/internal/poste"
	"github.com/giopera/post-viewer/backend/internal/worker"
)

const usage = `usage: post serve | post worker [--once] [loop|crawl|probe|couriers|hosts|atp|osm-feed|conflate|export] | post import LIST FILE | post healthcheck`

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	args := os.Args[1:]
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var err error
	switch args[0] {
	case "serve", "api":
		err = serve(ctx)
	case "worker":
		err = runWorker(ctx, args[1:])
	case "import":
		err = importFile(ctx, args[1:])
	case "healthcheck":
		err = healthcheck()
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func serve(ctx context.Context) error {
	cfg := config.Load()
	// Create/upgrade the schema before serving (waits for the database).
	pool, err := db.Connect(ctx, poolURL(cfg.DatabaseURL), 10, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.New(cfg, pool),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
	}()
	slog.Info("API listening", "addr", cfg.ListenAddr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// poolURL adds a short connect timeout for the API (a down database answers 503 quickly).
func poolURL(u string) string {
	if strings.Contains(u, "connect_timeout") {
		return u
	}
	sep := "?"
	if strings.Contains(u, "?") {
		sep = "&"
	}
	if strings.HasPrefix(u, "postgres://") || strings.HasPrefix(u, "postgresql://") {
		return u + sep + "connect_timeout=5"
	}
	return u + " connect_timeout=5"
}

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func runWorker(ctx context.Context, args []string) error {
	once := false
	cmd := "loop"
	for _, a := range args {
		switch a {
		case "--once":
			once = true
		case "loop", "crawl", "probe", "couriers", "hosts", "atp", "osm-feed", "conflate", "export":
			cmd = a
		default:
			return fmt.Errorf("unknown worker argument %q\n%s", a, usage)
		}
	}
	cfg := config.Load()
	if cmd == "probe" {
		return poste.Probe(ctx, cfg, os.Stdout)
	}
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return err
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, 4, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	switch cmd {
	case "couriers":
		return poste.Couriers(ctx, cfg, pool)
	case "hosts":
		n, err := conflate.FindHosts(ctx, cfg, pool)
		fmt.Println(n, "places looked up")
		return err
	case "atp":
		return poste.Fallback(ctx, cfg, pool)
	case "crawl":
		c := poste.NewCrawler(cfg, pool)
		for {
			busy, err := c.Step(ctx)
			if err != nil || !busy {
				return err
			}
			time.Sleep(time.Duration(cfg.CrawlDelayMS) * time.Millisecond)
		}
	case "osm-feed":
		sub, err := osmfeed.Register(ctx, cfg)
		if err != nil {
			return err
		}
		printJSON(sub)
		if _, err := osmfeed.EnsureView(ctx, cfg, pool); err != nil {
			return err
		}
		st, err := osmfeed.Sync(ctx, cfg, pool)
		fmt.Println(st)
		return err
	case "conflate":
		stats, err := conflate.Run(ctx, cfg, pool)
		if err == nil {
			printJSON(stats)
		}
		return err
	case "export":
		path, err := export.Run(ctx, cfg, pool)
		if err == nil {
			fmt.Println(path)
		}
		return err
	}
	worker.New(cfg, pool).Loop(ctx, once)
	return nil
}

func healthcheck() error {
	addr := config.Load().ListenAddr
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("healthz: HTTP %d", resp.StatusCode)
	}
	return nil
}

// importFile imports a local GeoJSON file of All The Places.
func importFile(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return errors.New(usage)
	}
	b, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	cfg := config.Load()
	pool, err := db.Connect(ctx, cfg.DatabaseURL, 4, 0)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := db.Migrate(ctx, pool); err != nil {
		return err
	}
	for _, src := range poste.Sources {
		if src.Key == args[0] {
			return poste.ImportATP(ctx, cfg, pool, src, b)
		}
	}
	return fmt.Errorf("unknown list %q", args[0])
}
