// Package main provides the entry point for the Tempura server.
package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/reearth/tempura/internal/config"
	"github.com/reearth/tempura/internal/handler"
	"github.com/reearth/tempura/internal/logging"
	"github.com/reearth/tempura/internal/mapper"
	"github.com/reearth/tempura/internal/pam"
	"github.com/reearth/tempura/internal/provider"
	"github.com/reearth/tempura/internal/server"
	"github.com/reearth/tempura/internal/store"
	"github.com/reearth/tempura/internal/version"
)

func main() {
	configPath := flag.String("config", "config.yaml", "Path to configuration file")
	pluginDir := flag.String("plugin-dir", "./plugins", "Directory containing Terraform provider plugins")
	lockFile := flag.String("lock-file", "", "Path to a Terraform dependency lock file (.terraform.lock.hcl) to verify provider plugins against")
	directAPI := flag.Bool("direct-api", false, "Enable manual PAM reconciliation endpoints")
	port := flag.Int("port", 8080, "HTTP server port")
	logLevel := flag.String("log-level", "info", "Log level (trace, debug, info, warn, error)")
	logFormat := flag.String("log-format", "text", "Log format (text, json)")
	useOTLP := flag.Bool("otlp", false, "Enable OTLP log export")
	showVersion := flag.Bool("version", false, "Show version information")
	flag.Parse()

	if *showVersion {
		info := version.Get()
		fmt.Printf("tempura %s\n", info.Version)
		if info.Commit != "" {
			fmt.Printf("  commit: %s\n", info.Commit)
		}
		if info.BuildTime != "" {
			fmt.Printf("  built:  %s\n", info.BuildTime)
		}
		os.Exit(0)
	}

	if envConfig := os.Getenv("TEMPURA_CONFIG"); envConfig != "" {
		*configPath = envConfig
	}
	if envPluginDir := os.Getenv("TEMPURA_PLUGIN_DIR"); envPluginDir != "" {
		*pluginDir = envPluginDir
	}
	if envLockFile := os.Getenv("TEMPURA_LOCK_FILE"); envLockFile != "" {
		*lockFile = envLockFile
	}
	if envPort := os.Getenv("PORT"); envPort != "" {
		var p int
		if _, err := fmt.Sscanf(envPort, "%d", &p); err == nil {
			*port = p
		}
	}
	if envLogLevel := os.Getenv("LOG_LEVEL"); envLogLevel != "" {
		*logLevel = envLogLevel
	}
	if envLogFormat := os.Getenv("LOG_FORMAT"); envLogFormat != "" {
		*logFormat = envLogFormat
	}
	if os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") != "" {
		*useOTLP = true
	}

	ctx := context.Background()

	versionInfo := version.Get()
	logCfg := logging.DefaultConfig()
	logCfg.Level = logging.ParseLevel(*logLevel)
	logCfg.Format = logging.ParseFormat(*logFormat)
	logCfg.UseOTLP = *useOTLP

	var logger *slog.Logger
	if *useOTLP {
		logProvider, err := logging.NewProvider(ctx, logCfg)
		if err != nil {
			fmt.Fprintf(os.Stderr, "failed to initialize logging: %v\n", err)
			os.Exit(1)
		}
		defer func() { _ = logProvider.Shutdown(ctx) }()
		logger = logging.NewOtelLogger("tempura", logCfg.Level)
	} else {
		logger = logging.NewLogger("tempura", logCfg.Level, logCfg.Format)
	}

	cfg, err := config.Load(ctx, *configPath)
	if err != nil {
		logger.Error("failed to load configuration", "error", err)
		os.Exit(1)
	}

	logger.Info("loaded configuration",
		"providers", len(cfg.Providers),
		"entitlements", len(cfg.Entitlements),
	)

	newLogger := func(name string) *slog.Logger {
		if *useOTLP {
			return logging.NewOtelLogger(name, logCfg.Level)
		}
		return logging.NewLogger(name, logCfg.Level, logCfg.Format)
	}

	providerLogger := newLogger("tempura.provider")
	installerLogger := newLogger("tempura.installer")
	managerLogger := newLogger("tempura.manager")

	providerFactory := provider.NewGRPCProviderFactory(*pluginDir, providerLogger)
	pluginInstaller := provider.NewInstaller(*pluginDir, installerLogger)

	providers := cfg.Providers
	if *lockFile != "" {
		lock, err := provider.LoadLockFile(*lockFile)
		if err != nil {
			logger.Error("failed to load lock file", "error", err)
			os.Exit(1)
		}
		providers, err = lock.Pin(cfg.Providers)
		if err != nil {
			logger.Error("configuration does not match the lock file", "error", err)
			os.Exit(1)
		}
		pluginInstaller.SetLockFile(lock)
		logger.Info("verifying provider plugins against lock file", "path", *lockFile)
	}

	providerManager := provider.NewManager(providerFactory, managerLogger)
	for _, providerCfg := range providers {
		providerManager.RegisterProvider(providerCfg)
	}

	entitlementMapper, err := mapper.New(cfg.Entitlements)
	if err != nil {
		logger.Error("failed to create mapper", "error", err)
		os.Exit(1)
	}

	var grantStore store.Store
	switch cfg.Store.Type {
	case "gcs":
		logger.Info("initializing GCS store",
			"bucket", cfg.Store.GCS.Bucket,
			"prefix", cfg.Store.GCS.Prefix,
		)
		gcsStore, err := store.NewGCSStore(ctx, cfg.Store.GCS.Bucket, cfg.Store.GCS.Prefix)
		if err != nil {
			logger.Error("failed to create GCS store", "error", err)
			os.Exit(1)
		}
		grantStore = gcsStore
	default:
		logger.Info("initializing memory store")
		grantStore = store.NewMemoryStore()
	}

	grantLogger := newLogger("tempura.grant")
	pubsubLogger := newLogger("tempura.pubsub")
	serverLogger := newLogger("tempura.server")

	pamClient, err := pam.NewClient(ctx)
	if err != nil {
		logger.Error("failed to create PAM client", "error", err)
		os.Exit(1)
	}

	grantHandler := handler.NewGrantHandler(
		providerManager,
		entitlementMapper,
		grantStore,
		grantLogger,
		pamClient,
	)
	pubsubHandler := handler.NewPubSubHandler(grantHandler, pubsubLogger)

	serverCfg := server.DefaultConfig()
	serverCfg.Port = *port
	serverCfg.DirectAPI = *directAPI
	srv := server.New(grantHandler, pubsubHandler, serverCfg, serverLogger)

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		logger.Info("installing required plugins")
		if err := pluginInstaller.EnsurePlugins(ctx, providers); err != nil {
			if ctx.Err() != nil {
				return
			}
			logger.Error("failed to install plugins", "error", err)
			os.Exit(1)
		}
		logger.Info("all plugins installed")
		srv.SetReady(true)
	}()

	logger.Info("starting Tempura server",
		slog.Int("port", *port),
		slog.String("version", versionInfo.Version),
		slog.String("commit", versionInfo.Commit),
	)
	if err := srv.Run(ctx); err != nil {
		logger.Error("server error", "error", err)
		os.Exit(1)
	}
	if err := providerManager.Close(); err != nil {
		logger.Error("failed to close providers", "error", err)
	}
	if err := grantStore.Close(); err != nil {
		logger.Error("failed to close store", "error", err)
	}
}
