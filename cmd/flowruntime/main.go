package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/flowruntime/flowruntime/internal/auth"
	"github.com/flowruntime/flowruntime/internal/compiler"
	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/httpclient"
	"github.com/flowruntime/flowruntime/internal/httpserver"
	"github.com/flowruntime/flowruntime/internal/ir"
	"github.com/flowruntime/flowruntime/internal/observability"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "flowruntime:", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "init", "dev", "test", "build", "validate", "dry-run", "simulate", "executions", "version":
			return runCommand(os.Args[1], os.Args[2:])
		}
	}
	return runServer(os.Args[1:])
}

func runServer(args []string) error {
	flags := flag.NewFlagSet("flowruntime", flag.ContinueOnError)
	configPath := flags.String("config", "flow.yaml", "path to FlowRuntime YAML file")
	validateOnly := flags.Bool("validate", false, "validate and compile configuration, then exit")
	if err := flags.Parse(args); err != nil {
		return err
	}

	cfg, err := config.LoadFile(*configPath)
	if err != nil {
		return fmt.Errorf("configuration error: %w", err)
	}
	program, err := compiler.Compile(cfg)
	if err != nil {
		return fmt.Errorf("workflow compilation error: %w", err)
	}
	if *validateOnly {
		fmt.Printf("configuration valid: service=%s endpoints=%d dependencies=%d\n", program.Service, len(program.Endpoints), len(program.Dependencies))
		return nil
	}

	telemetry, err := observability.New(context.Background(), program.Service, program.Version)
	if err != nil {
		return fmt.Errorf("observability initialization error: %w", err)
	}
	logger := telemetry.Logger()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := telemetry.Shutdown(ctx); err != nil {
			logger.Error("telemetry_shutdown_failed", "error", err.Error())
		}
	}()

	var executionStore engine.ExecutionStore
	storeDir := strings.TrimSpace(os.Getenv("FLOW_EXECUTION_STORE_DIR"))
	storeDSN := strings.TrimSpace(os.Getenv("FLOW_EXECUTION_STORE_DSN"))
	if storeDir != "" && storeDSN != "" {
		return fmt.Errorf("configure only one of FLOW_EXECUTION_STORE_DIR or FLOW_EXECUTION_STORE_DSN")
	}
	var executionDB *sql.DB
	if storeDSN != "" {
		executionDB, err = sql.Open("pgx", storeDSN)
		if err != nil {
			return fmt.Errorf("open PostgreSQL execution store: %w", err)
		}
		defer executionDB.Close()
		executionDB.SetMaxOpenConns(20)
		executionDB.SetMaxIdleConns(5)
		executionDB.SetConnMaxLifetime(30 * time.Minute)
		pingCtx, pingCancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := executionDB.PingContext(pingCtx); err != nil {
			pingCancel()
			return fmt.Errorf("connect to PostgreSQL execution store: %w", err)
		}
		pingCancel()
		postgresStore, storeErr := engine.NewPostgresStore(executionDB)
		if storeErr != nil {
			return fmt.Errorf("execution store initialization error: %w", storeErr)
		}
		if strings.EqualFold(strings.TrimSpace(os.Getenv("FLOW_EXECUTION_STORE_AUTO_MIGRATE")), "true") {
			migrationCtx, migrationCancel := context.WithTimeout(context.Background(), 15*time.Second)
			storeErr = postgresStore.Migrate(migrationCtx)
			migrationCancel()
			if storeErr != nil {
				return fmt.Errorf("execution store migration error: %w", storeErr)
			}
		} else {
			checkCtx, checkCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, storeErr = postgresStore.ListRecoverable(checkCtx)
			checkCancel()
			if storeErr != nil {
				return fmt.Errorf("execution store schema check failed (apply migrations/001_flowruntime_executions.sql or enable auto-migrate): %w", storeErr)
			}
		}
		executionStore = postgresStore
		logger.Info("postgres_execution_store_enabled", "mode", "distributed", "auto_migrate", strings.EqualFold(strings.TrimSpace(os.Getenv("FLOW_EXECUTION_STORE_AUTO_MIGRATE")), "true"))
	} else if storeDir != "" {
		fileStore, storeErr := engine.NewFileStore(storeDir)
		if storeErr != nil {
			return fmt.Errorf("execution store initialization error: %w", storeErr)
		}
		executionStore = fileStore
		logger.Warn("file_execution_store_enabled", "directory", storeDir, "mode", "single-process")
	}

	recoveryConcurrency := 8
	if configured := strings.TrimSpace(os.Getenv("FLOW_EXECUTION_RECOVERY_CONCURRENCY")); configured != "" {
		recoveryConcurrency, err = strconv.Atoi(configured)
		if err != nil || recoveryConcurrency < 1 {
			return fmt.Errorf("invalid FLOW_EXECUTION_RECOVERY_CONCURRENCY %q", configured)
		}
	}
	leaseDuration := 30 * time.Second
	if configured := strings.TrimSpace(os.Getenv("FLOW_EXECUTION_LEASE_DURATION")); configured != "" {
		leaseDuration, err = time.ParseDuration(configured)
		if err != nil {
			return fmt.Errorf("invalid FLOW_EXECUTION_LEASE_DURATION: %w", err)
		}
	}
	outboundPolicies := make(map[string]httpclient.DependencyPolicy, len(program.Dependencies))
	for name, dependency := range program.Dependencies {
		policy := httpclient.DependencyPolicy{
			BaseURL: dependency.BaseURL, AllowedCIDRs: append([]string(nil), dependency.AllowedCIDRs...),
		}
		if dependency.Auth != nil {
			policy.Auth = &httpclient.OAuth2Config{
				TokenURL: dependency.Auth.TokenURL, ClientIDEnv: dependency.Auth.ClientIDEnv,
				ClientSecretEnv: dependency.Auth.ClientSecretEnv, Scopes: append([]string(nil), dependency.Auth.Scopes...),
				Audience: dependency.Auth.Audience, AllowedCIDRs: append([]string(nil), dependency.Auth.AllowedCIDRs...), CAFile: dependency.Auth.CAFile,
			}
		}
		if dependency.TLS != nil {
			policy.TLS = &httpclient.TLSConfig{
				CAFile: dependency.TLS.CAFile, CertFile: dependency.TLS.CertFile,
				KeyFile: dependency.TLS.KeyFile, ServerName: dependency.TLS.ServerName,
			}
		}
		outboundPolicies[name] = policy
	}
	outboundClient, err := httpclient.NewWithPolicies(outboundPolicies)
	if err != nil {
		return fmt.Errorf("outbound security initialization error: %w", err)
	}
	eng, err := engine.NewWithOptions(program.Dependencies, outboundClient, engine.Options{
		MaxConcurrentCalls:      program.Runtime.MaxConcurrentCalls,
		MaxConcurrentBranches:   program.Runtime.MaxConcurrentBranches,
		MaxConcurrentRecoveries: recoveryConcurrency,
		Observer:                telemetry,
		Store:                   executionStore,
		WorkerID:                strings.TrimSpace(os.Getenv("FLOW_EXECUTION_WORKER_ID")),
		LeaseDuration:           leaseDuration,
	})
	if err != nil {
		return fmt.Errorf("engine initialization error: %w", err)
	}
	workflows := make(map[string]ir.Workflow, len(program.Endpoints))
	for _, endpoint := range program.Endpoints {
		workflows[endpoint.Workflow.Name] = endpoint.Workflow
	}
	handler := http.Handler(httpserver.NewWithObservability(program, eng, telemetry))
	authEnabled := strings.ToLower(strings.TrimSpace(os.Getenv("FLOW_AUTH_ENABLED")))
	if authEnabled != "" && authEnabled != "true" && authEnabled != "false" {
		return fmt.Errorf("FLOW_AUTH_ENABLED must be true or false")
	}
	if authEnabled == "true" {
		issuer := strings.TrimSpace(os.Getenv("FLOW_AUTH_ISSUER"))
		audience := strings.TrimSpace(os.Getenv("FLOW_AUTH_AUDIENCE"))
		validator, authErr := auth.NewOIDC(context.Background(), auth.Config{Issuer: issuer, Audience: audience, RequiredScopes: auth.ParseScopes(os.Getenv("FLOW_AUTH_REQUIRED_SCOPES"))})
		if authErr != nil {
			return fmt.Errorf("inbound OIDC initialization error: %w", authErr)
		}
		handler = validator.Middleware(handler)
		logger.Info("inbound_oidc_authentication_enabled", "issuer", issuer, "audience", audience)
	} else {
		logger.Warn("inbound_authentication_disabled", "reason", "FLOW_AUTH_ENABLED is not true")
	}
	requestContext, cancelRequests := context.WithCancel(context.Background())
	defer cancelRequests()
	srv := &http.Server{
		Addr:              program.Address,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return requestContext
		},
	}

	signalCtx, stopSignals := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSignals()
	if executionStore != nil {
		if _, distributed := executionStore.(engine.CoordinatedExecutionStore); distributed {
			go func() {
				interval := 5 * time.Second
				if configured := strings.TrimSpace(os.Getenv("FLOW_EXECUTION_RECOVERY_INTERVAL")); configured != "" {
					parsed, parseErr := time.ParseDuration(configured)
					if parseErr != nil || parsed <= 0 {
						logger.Error("invalid_recovery_interval", "value", configured, "error", parseErr)
						return
					}
					interval = parsed
				}
				onResult := func(result engine.RecoveryResult) {
					if result.Err != nil {
						logger.Error("execution_recovery_failed", "execution_id", result.ExecutionID, "workflow", result.WorkflowName, "error", result.Err.Error())
					} else {
						logger.Info("execution_recovered", "execution_id", result.ExecutionID, "workflow", result.WorkflowName)
					}
				}
				for signalCtx.Err() == nil {
					workerErr := eng.RunRecoveryWorker(signalCtx, workflows, interval, onResult)
					if signalCtx.Err() != nil {
						return
					}
					logger.Error("execution_recovery_worker_stopped", "error", workerErr.Error(), "retry_in", "5s")
					timer := time.NewTimer(5 * time.Second)
					select {
					case <-signalCtx.Done():
						timer.Stop()
						return
					case <-timer.C:
					}
				}
			}()
		} else {
			recoveryResults, recoveryErr := eng.Recover(context.Background(), workflows)
			if recoveryErr != nil {
				return fmt.Errorf("execution recovery error: %w", recoveryErr)
			}
			for _, result := range recoveryResults {
				if result.Err != nil {
					logger.Error("execution_recovery_failed", "execution_id", result.ExecutionID, "workflow", result.WorkflowName, "error", result.Err.Error())
				} else {
					logger.Info("execution_recovered", "execution_id", result.ExecutionID, "workflow", result.WorkflowName)
				}
			}
		}
	}
	listener, err := net.Listen("tcp", program.Address)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", program.Address, err)
	}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()
	telemetry.SetReady(true)
	logger.Info("server_started", "service", program.Service, "version", program.Version, "address", program.Address)
	select {
	case <-signalCtx.Done():
		logger.Info("shutdown_signal_received")
	case serveErrValue := <-serveErr:
		telemetry.SetReady(false)
		if serveErrValue != nil && !errors.Is(serveErrValue, http.ErrServerClosed) {
			return fmt.Errorf("HTTP server failed: %w", serveErrValue)
		}
		return nil
	}

	// Stop receiving new work before draining in-flight requests.
	telemetry.SetReady(false)
	drainDelay := envDuration("FLOW_SHUTDOWN_DRAIN", time.Second)
	if drainDelay > 0 {
		time.Sleep(drainDelay)
	}
	shutdownTimeout := envDuration("FLOW_SHUTDOWN_TIMEOUT", 15*time.Second)
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), shutdownTimeout)
	shutdownErr := srv.Shutdown(shutdownCtx)
	if shutdownErr != nil {
		logger.Error("graceful_shutdown_timeout", "error", shutdownErr.Error())
		// Cancel the server base context so running workflows stop before force-close.
		cancelRequests()
		_ = srv.Close()
	}
	cancelShutdown()
	logger.Info("server_stopped")
	return shutdownErr
}

func envDuration(name string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed < 0 {
		return fallback
	}
	return parsed
}
