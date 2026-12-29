package app

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/BrightNetworks-kr/B-Flow/connectors/ai"
	"github.com/BrightNetworks-kr/B-Flow/internal/aiagent"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/BrightNetworks-kr/B-Flow/connectors/jira"
	"github.com/BrightNetworks-kr/B-Flow/database"
	"github.com/BrightNetworks-kr/B-Flow/internal/accounts"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent"
	"github.com/BrightNetworks-kr/B-Flow/internal/agent/runner"
	"github.com/BrightNetworks-kr/B-Flow/internal/approvals"
	"github.com/BrightNetworks-kr/B-Flow/internal/auth"
	"github.com/BrightNetworks-kr/B-Flow/internal/connection"
	"github.com/BrightNetworks-kr/B-Flow/internal/credential"
	"github.com/BrightNetworks-kr/B-Flow/internal/integrations"
	"github.com/BrightNetworks-kr/B-Flow/internal/notify"
	"github.com/BrightNetworks-kr/B-Flow/internal/operator"
	"github.com/BrightNetworks-kr/B-Flow/internal/polling"
	"github.com/BrightNetworks-kr/B-Flow/internal/privacy"
	"github.com/BrightNetworks-kr/B-Flow/internal/queue"
	"github.com/BrightNetworks-kr/B-Flow/internal/quota"
	"github.com/BrightNetworks-kr/B-Flow/internal/server"
	"github.com/BrightNetworks-kr/B-Flow/internal/system"
	"github.com/BrightNetworks-kr/B-Flow/internal/webhook"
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
	case "agent":
		runner.Version = Version
		return runner.Run(ctx, os.Getenv("BRIGHTFLOW_AGENT_CONFIG_FILE"))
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
	case "serve", "server", "worker", "poller", "migrate", "create-account":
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
	if mode == "create-account" {
		return createAccount(ctx, pool)
	}
	integrations.Register()
	agents, err := agent.LoadMaster(pool, os.Getenv("BRIGHTFLOW_AGENT_REGISTRY_FILE"))
	if err != nil {
		return err
	}
	switch os.Getenv("BRIGHTFLOW_AGENT_ENROLLMENT") {
	case "managed":
		if err := agents.EnableEnrollment(); err != nil {
			return err
		}
	case "":
	default:
		return errors.New("BRIGHTFLOW_AGENT_ENROLLMENT must be managed or unset")
	}
	// Machine agents can be a premium feature of hosted plans (ADR 0028).
	switch os.Getenv("BRIGHTFLOW_AGENTS_PLAN") {
	case "premium":
		agents.PremiumOnly = true
	case "", "all":
	default:
		return errors.New("BRIGHTFLOW_AGENTS_PLAN must be premium, all or unset")
	}
	workflow.Register(agents.Extension())
	limits, err := quota.FromEnvironment()
	if err != nil {
		return err
	}
	key, err := credential.FromEnvironment()
	if err != nil {
		return err
	}
	var connections *connection.Service
	var engine *polling.Engine
	var aiAgents *aiagent.Service
	if key != nil {
		network, err := jira.NetworkFromEnvironment()
		if err != nil {
			return err
		}
		client := jira.NewNetworkClient(network)
		connections = connection.New(pool, key, client)
		// AI agents use the same outbound transport (ADR 0028).
		aiAgents = aiagent.New(pool, key, ai.New(client.HTTP()))
		integrations.ConfigureAI(aiAgents)
		// API tokens are internal-use only (Atlassian forbids collecting them).
		connections.RefuseInternalAuth = os.Getenv("BRIGHTFLOW_INTERNAL_AUTH") != "allow"
		// BrightFlow connects to Atlassian Cloud only; new Jira Data Center
		// connections are refused unless explicitly allowed (ADR 0022).
		connections.AllowDataCenter = os.Getenv("BRIGHTFLOW_JIRA_DATA_CENTER") == "allow"
		connections.Limits = limits
		connections.Atlassian, err = connection.AtlassianFromEnvironment()
		if err != nil {
			return err
		}
		connections.ReportConnection = strings.TrimSpace(os.Getenv("BRIGHTFLOW_ATLASSIAN_REPORT_CONNECTION"))
		// Gmail connections use BrightFlow's Google OAuth client; every role
		// that runs actions needs it to refresh tokens. The web role reports
		// configuration errors when it reads the same settings below.
		if accountConfig, err := accounts.FromEnvironment(); err == nil {
			connections.PublicURL = accountConfig.PublicURL
			// Gmail also needs the gmail.send scope and the connection callback
			// registered on the Google OAuth client, so it is opt-in.
			if g := accountConfig.Google; g != nil && os.Getenv("BRIGHTFLOW_GMAIL_CONNECTOR") == "enabled" {
				connections.Google = &connection.GoogleApp{ClientID: g.ClientID, ClientSecret: g.ClientSecret}
			}
		}
		opts := polling.DefaultOptions()
		minimum, err := strconv.Atoi(env("BRIGHTFLOW_MIN_POLL_INTERVAL", "60"))
		if err != nil || minimum < 30 || minimum > 86400 {
			return errors.New("BRIGHTFLOW_MIN_POLL_INTERVAL must be between 30 and 86400 seconds")
		}
		opts.MinInterval = time.Duration(minimum) * time.Second
		opts.Limits = limits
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
		// Failure digests need a mailer; without SMTP or Resend they are off (ADR 0024).
		var notifier *notify.Notifier
		var approvalMail approvals.MailWorker
		if accountConfig, err := accounts.FromEnvironment(); err == nil {
			if mailer := accountConfig.Mailer(); mailer != nil {
				notifier = &notify.Notifier{Pool: pool, Mailer: mailer, PublicURL: accountConfig.PublicURL}
				approvalMail = approvals.MailWorker{Mailer: mailer, PublicURL: accountConfig.PublicURL}
			}
		}
		var reporter *privacy.Reporter
		if connections != nil && connections.Atlassian != nil {
			reporter = &privacy.Reporter{Pool: pool, API: connections}
		}
		client, err := queue.New(pool, queue.Config{
			Workers: count, Workflows: mode != "poller", Polling: mode != "worker", PollingWorkers: pollers, Engine: engine,
			EventRetention: time.Duration(retention) * 24 * time.Hour, Limits: limits, Notifier: notifier, ApprovalMail: approvalMail, Privacy: reporter,
		})
		if err != nil {
			return err
		}
		integrations.ConfigureApprovals(approvals.New(pool, client))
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
	var handler, operatorHandler, webhookHandler http.Handler
	operatorAddr := os.Getenv("BRIGHTFLOW_OPERATOR_ADDR")
	webhookAddr := ""
	if mode == "worker" || mode == "poller" {
		handler = server.Health(pool)
		operatorAddr = ""
	} else {
		secure, err := strconv.ParseBool(env("BRIGHTFLOW_SECURE_COOKIE", "true"))
		if err != nil {
			return errors.New("invalid BRIGHTFLOW_SECURE_COOKIE")
		}
		store := auth.NewStore(pool)
		proxies, err := server.ParseTrustedProxies(os.Getenv("BRIGHTFLOW_TRUSTED_PROXIES"))
		if err != nil {
			return err
		}
		options := []server.Option{server.WithClientIPHeader(os.Getenv("BRIGHTFLOW_CLIENT_IP_HEADER")), server.WithTrustedProxies(proxies)}
		accountConfig, err := accounts.FromEnvironment()
		if err != nil {
			return err
		}
		hsts, err := server.HSTSFromEnvironment(accountConfig.PublicURL, os.Getenv("BRIGHTFLOW_HSTS_MAX_AGE"))
		if err != nil {
			return err
		}
		options = append(options, server.WithHSTS(hsts))
		service := accounts.New(accountConfig, pool, store, accountConfig.Mailer(), nil)
		options = append(options, server.WithAccounts(service))
		status := service.Status()
		slog.Info("Accounts", "public_url", accountConfig.PublicURL, "signup", status.Signup, "email", status.Email, "google", status.Google)
		manager := polling.NewManager(pool, engine, jobs)
		manager.Limits = limits
		workflows := workflow.New(pool, jobs)
		workflows.Limits = limits
		options = append(options, server.WithLimits(limits), server.WithHosted(operatorAddr != ""))
		// Webhook triggers (ADR 0026) are received on the main listener and,
		// when BRIGHTFLOW_WEBHOOK_ADDR is set, also on a listener that serves nothing else.
		hooks := webhook.New(pool, jobs, limits)
		options = append(options, server.WithWebhooks(hooks))
		if addr := os.Getenv("BRIGHTFLOW_WEBHOOK_ADDR"); addr != "" {
			webhookAddr = addr
			webhookHandler = server.WebhookHandler(pool, hooks, hsts)
		}
		downloadDir := os.Getenv("BRIGHTFLOW_AGENT_DOWNLOAD_DIR")
		if downloadDir == "" {
			if binary, err := os.Executable(); err == nil {
				downloadDir = filepath.Join(filepath.Dir(binary), "agent-downloads")
			}
		}
		options = append(options, server.WithAgents(agents), server.WithAgentDownloads(downloadDir))
		options = append(options, server.WithApprovals(approvals.New(pool, jobs)))
		if aiAgents != nil {
			options = append(options, server.WithAIAgents(aiAgents))
		}
		slog.Info("Usage limits", "connections", limits.Connections, "active_workflows", limits.ActiveWorkflows, "monthly_executions", limits.MonthlyExecutions)
		handler = server.New(store, web.Assets(), secure, connections, workflows, manager, options...)
		if operatorAddr != "" {
			token, err := operatorToken()
			if err != nil {
				return err
			}
			health := system.New(pool, engine != nil)
			operatorHandler = operator.Handler(operator.New(pool, health), token)
		}
	}
	servers := []*http.Server{{Addr: addr, Handler: handler}}
	names := []string{"HTTP server listening"}
	if operatorHandler != nil {
		servers = append(servers, &http.Server{Addr: operatorAddr, Handler: operatorHandler})
		names = append(names, "Operator API listening")
	}
	if webhookHandler != nil {
		servers = append(servers, &http.Server{Addr: webhookAddr, Handler: webhookHandler})
		names = append(names, "Webhook listener listening")
	}
	done := make(chan error, len(servers))
	for i, srv := range servers {
		srv.ReadHeaderTimeout, srv.ReadTimeout, srv.WriteTimeout, srv.IdleTimeout, srv.MaxHeaderBytes = 5*time.Second, 10*time.Second, 30*time.Second, time.Minute, 16384
		listener, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			for _, started := range servers[:i] {
				_ = started.Close()
			}
			return err
		}
		slog.Info(names[i], "address", listener.Addr().String(), "role", mode)
		go func() { done <- srv.Serve(listener) }()
	}
	var failure error
	select {
	case failure = <-done:
	case <-ctx.Done():
	}
	stop, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, srv := range servers {
		if err := srv.Shutdown(stop); err != nil {
			_ = srv.Close()
			failure = errors.Join(failure, err)
		}
	}
	if failure != nil && !errors.Is(failure, http.ErrServerClosed) {
		return failure
	}
	return nil
}

// operatorToken reads the operator API bearer token from BRIGHTFLOW_OPERATOR_TOKEN_FILE.
func operatorToken() (string, error) {
	path := os.Getenv("BRIGHTFLOW_OPERATOR_TOKEN_FILE")
	if path == "" {
		return "", errors.New("BRIGHTFLOW_OPERATOR_ADDR requires BRIGHTFLOW_OPERATOR_TOKEN_FILE")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read operator token: %w", err)
	}
	token := strings.TrimSpace(string(data))
	if len(token) < operator.MinTokenLength {
		return "", fmt.Errorf("the operator token must be at least %d characters", operator.MinTokenLength)
	}
	return token, nil
}

// createAccount creates a verified password account with its own workspace
// from BRIGHTFLOW_NEW_EMAIL, BRIGHTFLOW_NEW_WORKSPACE and a password read from
// standard input. Operators use it for internal accounts and development.
func createAccount(ctx context.Context, pool *pgxpool.Pool) error {
	email := accounts.NormalizeEmail(os.Getenv("BRIGHTFLOW_NEW_EMAIL"))
	workspace := strings.TrimSpace(os.Getenv("BRIGHTFLOW_NEW_WORKSPACE"))
	if email == "" || workspace == "" || len(workspace) > 120 {
		return errors.New("set BRIGHTFLOW_NEW_EMAIL and BRIGHTFLOW_NEW_WORKSPACE, and pass the password on standard input")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	password := strings.TrimRight(line, "\r\n")
	if len([]rune(password)) < accounts.MinPassword || len(password) > 256 {
		return fmt.Errorf("the password must be %d to 256 characters", accounts.MinPassword)
	}
	timezone := env("BRIGHTFLOW_DEFAULT_TIMEZONE", "Asia/Seoul")
	if _, err := time.LoadLocation(timezone); err != nil {
		return errors.New("invalid BRIGHTFLOW_DEFAULT_TIMEZONE")
	}
	if err := auth.NewStore(pool).CreateAccount(ctx, email, password, workspace, timezone); err != nil {
		return fmt.Errorf("create account: %w", err)
	}
	fmt.Println("Account created:", email)
	return nil
}
