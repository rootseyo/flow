package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/workflow"
	"github.com/BrightNetworks-kr/B-Flow/web"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
)

var Version = "0.1.0-dev"
var Revision = "unknown"

func env(key, fallback string) string {
	if s := os.Getenv(key); s != "" {
		return s
	}
	return fallback
}

func Run(ctx context.Context, args []string) error {
	mode := env("BRIGHTFLOW_MODE", "serve")
	if len(args) > 1 {
		return errors.New("expected one command")
	}
	if len(args) == 1 {
		mode = args[0]
	}
	addr := env("BRIGHTFLOW_ADDR", "127.0.0.1:8080")
	switch mode {
	case "version":
		fmt.Printf("BrightFlow %s (%s)\n", Version, Revision)
		return nil
	case "healthcheck":
		_, port, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		client := http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get("http://127.0.0.1:" + port + "/readyz")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return errors.New("application is not ready")
		}
		return nil
	case "serve", "server", "worker", "poller", "migrate":
	case "gateway", "scheduler":
		return fmt.Errorf("the %s role is planned and not available in this version", mode)
	default:
		return fmt.Errorf("unsupported command %q", mode)
	}
	cfg, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		return errors.New("invalid PostgreSQL configuration")
	}
	if path := os.Getenv("BRIGHTFLOW_DB_PASSWORD_FILE"); path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		cfg.ConnConfig.Password = strings.TrimSpace(string(b))
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	migrationCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	err = database.Migrate(migrationCtx, pool)
	cancel()
	if err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	if mode == "migrate" {
		return nil
	}
	integrations.Register()
	key, err := credential.FromEnvironment()
	if err != nil {
		return err
	}
	var connections *connection.Service
	var engine *polling.Engine
	if key != nil {
		network, err := jira.NetworkFromEnvironment()
		if err != nil {
			return err
		}
		connections = connection.New(pool, key, jira.NewNetworkClient(network))
		opts := polling.DefaultOptions()
		minimum, err := strconv.Atoi(env("BRIGHTFLOW_MIN_POLL_INTERVAL", "60"))
		if err != nil || minimum < 30 || minimum > 86400 {
			return errors.New("BRIGHTFLOW_MIN_POLL_INTERVAL must be between 30 and 86400 seconds")
		}
		opts.MinInterval = time.Duration(minimum) * time.Second
		engine = polling.New(pool, connections, opts)
		integrations.Configure(pool, connections)
	} else if mode == "poller" {
		return errors.New("the poller role requires BRIGHTFLOW_CREDENTIAL_KEY")
	}
	var jobs *river.Client[pgx.Tx]
	if mode == "serve" || mode == "worker" || mode == "poller" {
		count, err := strconv.Atoi(env("BRIGHTFLOW_WORKERS", "4"))
		if err != nil || count < 1 {
			return errors.New("invalid BRIGHTFLOW_WORKERS")
		}
		retention, err := strconv.Atoi(env("BRIGHTFLOW_EVENT_RETENTION_DAYS", "90"))
		if err != nil || retention < 31 {
			return errors.New("BRIGHTFLOW_EVENT_RETENTION_DAYS must be at least 31")
		}
		pollers, err := strconv.Atoi(env("BRIGHTFLOW_POLL_WORKERS", "2"))
		if err != nil || pollers < 1 {
			return errors.New("invalid BRIGHTFLOW_POLL_WORKERS")
		}
		client, err := queue.New(pool, queue.Config{
			Workers: count, Workflows: mode != "poller", Polling: mode != "worker", PollingWorkers: pollers, Engine: engine,
			EventRetention: time.Duration(retention) * 24 * time.Hour,
		})
		if err != nil {
			return err
		}
		if err = client.Start(ctx); err != nil {
			return err
		}
		defer func() {
			stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := client.Stop(stop); err != nil {
				slog.Error("Worker shutdown failed")
			}
		}()
		jobs = client
	} else if jobs, err = queue.Inserter(pool); err != nil {
		return err
	}
	var handler http.Handler
	if mode == "worker" || mode == "poller" {
		handler = server.Health(pool)
	} else {
		secure, err := strconv.ParseBool(env("BRIGHTFLOW_SECURE_COOKIE", "true"))
		if err != nil {
			return errors.New("invalid BRIGHTFLOW_SECURE_COOKIE")
		}
		manager := polling.NewManager(pool, engine, jobs)
		handler = server.New(auth.NewStore(pool), web.Assets(), secure, connections, workflow.New(pool, jobs), manager)
	}
	srv := &http.Server{Addr: addr, Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16384}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	slog.Info("HTTP server listening", "address", listener.Addr().String(), "role", mode)
	done := make(chan error, 1)
	go func() { done <- srv.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(stop); err != nil {
		_ = srv.Close()
		return err
	}
	if err := <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
