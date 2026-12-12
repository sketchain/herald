package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mark3labs/mcp-go/server"

	"github.com/sketchain/litmus/internal/auth"
	"github.com/sketchain/litmus/internal/config"
	litmusmcp "github.com/sketchain/litmus/internal/mcp"
	authmw "github.com/sketchain/litmus/internal/mcp/middleware"
	"github.com/sketchain/litmus/internal/registry"
	"github.com/sketchain/litmus/internal/router"
	"github.com/sketchain/litmus/internal/store"
)

// Build information, injected with -ldflags "-X main.version=... -X main.commit=... -X main.buildTime=...".
var (
	version   = "dev"
	commit    = "unknown"
	buildTime = "unknown"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	switch os.Args[1] {
	case "serve":
		cmdServe(os.Args[2:])
	case "version":
		fmt.Printf("litmus %s (commit %s, built %s)\n", version, commit, buildTime)
	case "check":
		cmdCheck(os.Args[2:])
	case "health":
		cmdHealth(os.Args[2:])
	case "rotate-secret":
		cmdRotateSecret(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n", os.Args[1])
		printUsage()
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintf(os.Stderr, "Usage: litmus <command> [flags]\n\n")
	fmt.Fprintf(os.Stderr, "Commands:\n")
	fmt.Fprintf(os.Stderr, "  serve           Start the Litmus server\n")
	fmt.Fprintf(os.Stderr, "  check           Validate configuration\n")
	fmt.Fprintf(os.Stderr, "  health          Check if the server is running\n")
	fmt.Fprintf(os.Stderr, "  rotate-secret   Generate new OAuth client secrets (--client <id> for one client; invalidates its sessions)\n")
	fmt.Fprintf(os.Stderr, "  version         Print version\n")
}

func cmdServe(args []string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config file")
	_ = fs.Parse(args) // ExitOnError handles errors

	cfg, err := loadConfig(*configPath)
	if err != nil {
		slog.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	// Load or auto-generate each client's secret (env var takes precedence)
	if err := ensureClientSecrets(cfg, *configPath); err != nil {
		slog.Error("failed to load client secrets", "error", err)
		os.Exit(1)
	}

	setupLogging(cfg)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	err = run(ctx, cfg)
	stop()
	if err != nil {
		slog.Error("server error", "error", err)
		os.Exit(1)
	}
}

func cmdCheck(args []string) {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config file")
	_ = fs.Parse(args) // ExitOnError handles errors

	_, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		os.Exit(1)
	}

	fmt.Println("configuration is valid")
}

func cmdHealth(args []string) {
	fs := flag.NewFlagSet("health", flag.ExitOnError)
	port := fs.Int("port", defaultHealthPort(), "server port (default: $LITMUS_PORT or 8420)")
	_ = fs.Parse(args) // ExitOnError handles errors

	url := fmt.Sprintf("http://127.0.0.1:%d/health", *port)
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintf(os.Stderr, "unhealthy: %v\n", err)
		os.Exit(1)
	}
	status := resp.StatusCode
	_ = resp.Body.Close()

	if status != http.StatusOK {
		fmt.Fprintf(os.Stderr, "unhealthy: status %d\n", status)
		os.Exit(1)
	}
	fmt.Println("healthy")
}

// defaultHealthPort is $LITMUS_PORT when set (as in the container image), else 8420.
func defaultHealthPort() int {
	if v := os.Getenv(config.EnvPort); v != "" {
		if p, err := strconv.Atoi(v); err == nil {
			return p
		}
	}
	return 8420
}

func cmdRotateSecret(args []string) {
	fs := flag.NewFlagSet("rotate-secret", flag.ExitOnError)
	configPath := fs.String("config", "", "path to config file")
	clientID := fs.String("client", "", "client id to rotate (default: every configured client)")
	_ = fs.Parse(args) // ExitOnError handles errors

	cfg, err := loadConfig(*configPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "configuration error: %v\n", err)
		os.Exit(1)
	}

	var targets []config.ClientConfig
	for _, c := range cfg.Auth.Clients {
		if *clientID == "" || c.ID == *clientID {
			targets = append(targets, c)
		}
	}
	if len(targets) == 0 {
		fmt.Fprintf(os.Stderr, "error: no client with id %q in auth.clients\n", *clientID)
		os.Exit(1)
	}

	dir := configDirFrom(*configPath)
	for _, c := range targets {
		if _, err := auth.RotateSecret(dir, c.ID); err != nil {
			fmt.Fprintf(os.Stderr, "error rotating %s: %v\n", c.ID, err)
			os.Exit(1)
		}
		fmt.Printf("Rotated secret of %s (%s): %s\n", c.Name, c.ID, filepath.Join(dir, auth.SecretFileName(c.ID)))
		if os.Getenv(config.ClientSecretEnv(c.ID)) != "" {
			fmt.Printf("  warning: %s is set and overrides the secret file\n", config.ClientSecretEnv(c.ID))
		}
	}
	fmt.Println("Restart Litmus to apply. Sessions of the rotated clients are invalidated; reconnect them with the new secret.")
}

// ensureClientSecrets fills each client's secret.
// Priority: env var LITMUS_CLIENT_SECRET_<ID> (already applied by the config
// loader) > the client's secret.<id> file in the config directory, created
// with a random secret on first start.
func ensureClientSecrets(cfg *config.Config, configPath string) error {
	dir := configDirFrom(configPath)
	for i := range cfg.Auth.Clients {
		c := &cfg.Auth.Clients[i]
		if c.Secret != "" {
			slog.Info("client secret loaded from environment", "client", c.ID, "env", config.ClientSecretEnv(c.ID))
			continue
		}
		secret, err := auth.LoadOrCreateSecret(dir, c.ID)
		if err != nil {
			return fmt.Errorf("client %s: %w", c.ID, err)
		}
		c.Secret = secret
		slog.Info("client secret loaded from file", "client", c.ID, "path", filepath.Join(dir, auth.SecretFileName(c.ID)))
	}
	return nil
}

// printBanner displays a formatted startup summary with server info and OAuth credentials.
func printBanner(cfg *config.Config) {
	addr := listenAddr(cfg)

	fmt.Fprintf(os.Stderr, "\n")
	fmt.Fprintf(os.Stderr, "  Litmus %s · multi-agent status registry\n", version)
	fmt.Fprintf(os.Stderr, "\n")
	fmt.Fprintf(os.Stderr, "  Server:          %s\n", addr)
	if cfg.Server.PublicURL != "" {
		fmt.Fprintf(os.Stderr, "  Public URL:      %s\n", cfg.Server.PublicURL)
	}
	fmt.Fprintf(os.Stderr, "  Database:        %s\n", cfg.Database.Path)
	fmt.Fprintf(os.Stderr, "\n")
	fmt.Fprintf(os.Stderr, "  MCP URL:         %s\n", mcpURL(cfg))
	fmt.Fprintf(os.Stderr, "  Server URL:      %s   (Litmus-iOS)\n", strings.TrimSuffix(mcpURL(cfg), "/mcp"))
	for _, c := range cfg.Auth.Clients {
		fmt.Fprintf(os.Stderr, "\n")
		fmt.Fprintf(os.Stderr, "  OAuth client %q:\n", c.Name)
		fmt.Fprintf(os.Stderr, "    Client ID:     %s\n", c.ID)
		fmt.Fprintf(os.Stderr, "    Client Secret: %s\n", c.Secret)
		fmt.Fprintf(os.Stderr, "    Redirect URIs: %s\n", strings.Join(c.RedirectURIs, ", "))
	}
	fmt.Fprintf(os.Stderr, "\n")
}

// mcpURL is the externally visible URL of the /mcp endpoint.
func mcpURL(cfg *config.Config) string {
	if cfg.Server.PublicURL != "" {
		return strings.TrimRight(cfg.Server.PublicURL, "/") + "/mcp"
	}
	return "http://" + listenAddr(cfg) + "/mcp"
}

func listenAddr(cfg *config.Config) string {
	return net.JoinHostPort(cfg.Server.Host, strconv.Itoa(cfg.Server.Port))
}

// configDirFrom returns the config directory. If a config file path is given,
// its parent directory is used; otherwise falls back to ~/.config/litmus.
func configDirFrom(configPath string) string {
	if configPath != "" {
		return filepath.Dir(configPath)
	}
	if home, err := os.UserHomeDir(); err == nil {
		return filepath.Join(home, ".config", "litmus")
	}
	return "."
}

func loadConfig(path string) (*config.Config, error) {
	if path != "" {
		return config.LoadFromFile(path)
	}
	return config.Load()
}

func setupLogging(cfg *config.Config) {
	var level slog.Level
	switch cfg.Server.LogLevel {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	handlers := []slog.Handler{
		slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}),
	}

	if cfg.Server.LogFile != "" {
		f, err := os.OpenFile(cfg.Server.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			slog.Warn("failed to open log file, using stdout only", "path", cfg.Server.LogFile, "error", err)
		} else {
			handlers = append(handlers, slog.NewJSONHandler(f, &slog.HandlerOptions{Level: level}))
		}
	}

	logger := slog.New(slog.NewMultiHandler(handlers...))
	slog.SetDefault(logger)
}

func run(ctx context.Context, cfg *config.Config) error {
	// --- SQLite Store ---
	dbPath := config.ExpandHome(cfg.Database.Path)
	db, err := store.NewSQLiteStore(dbPath)
	if err != nil {
		return fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = db.Close() }()

	slog.Info("database opened", "path", dbPath)

	// --- Registry ---
	reg := registry.NewService(db)

	// --- OAuth Server (backed by SQLite) ---
	authStore := auth.NewSQLiteAuthStore(db)
	oauth, err := auth.NewOAuthServerWithStore(cfg.Auth, cfg.Server.PublicURL, authStore)
	if err != nil {
		return fmt.Errorf("configuring OAuth: %w", err)
	}
	go oauth.StartCleanupLoop(ctx.Done())

	// --- MCP Server ---
	mcpServer := litmusmcp.NewServer(&litmusmcp.Deps{
		Registry: reg,
		MCPURL:   mcpURL(cfg),
		Version:  version,
	})
	mcpHTTP := server.NewStreamableHTTPServer(mcpServer)

	// --- HTTP Router ---
	trusted, err := config.ParseTrustedProxies(cfg.Server.TrustedProxies)
	if err != nil {
		return fmt.Errorf("configuring trusted proxies: %w", err)
	}
	handler, err := router.New(router.Options{
		OAuth:          oauth,
		Tokens:         reg,
		MCP:            mcpHTTP,
		RateLimit:      cfg.RateLimit,
		TrustedProxies: authmw.NewTrustedProxies(trusted),
	})
	if err != nil {
		return fmt.Errorf("building router: %w", err)
	}

	// --- HTTP Server (local) ---
	addr := listenAddr(cfg)
	if !config.IsLoopback(cfg.Server.Host) {
		slog.Warn("listening on a non-loopback address; expose Litmus only through a TLS reverse proxy (in Docker, publish the port on the host's 127.0.0.1)",
			"host", cfg.Server.Host)
	}
	srv := &http.Server{
		Addr:         addr,
		Handler:      handler,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 5 * time.Minute,
		IdleTimeout:  2 * time.Minute,
	}

	errCh := make(chan error, 1)

	// Start local server
	go func() {
		slog.Info("starting local server", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- fmt.Errorf("local server: %w", err)
		}
	}()

	// Print banner after all servers are started
	printBanner(cfg)
	slog.Info("litmus is ready", "local", addr)

	select {
	case err := <-errCh:
		return fmt.Errorf("server error: %w", err)
	case <-ctx.Done():
	}

	slog.Info("shutting down")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		slog.Warn("graceful shutdown timed out, forcing close", "error", err)
		_ = srv.Close()
	}

	return nil
}
