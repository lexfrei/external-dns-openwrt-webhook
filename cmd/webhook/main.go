package main

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/lexfrei/external-dns-openwrt-webhook/api/health"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/config"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/dnsmetrics"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/healthserver"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/middleware"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/provider"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/ubus"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/webhookserver"
	"github.com/prometheus/client_golang/prometheus"
	"sigs.k8s.io/external-dns/endpoint"
)

// Version and Gitsha are set at build time through -ldflags.
//
//nolint:gochecknoglobals // set by ldflags at build time
var (
	Version = "development"
	Gitsha  = "development"
)

const (
	maxHeaderBytes  = 64 << 10
	shutdownTimeout = 10 * time.Second
	webhookServer   = "webhook"
	healthServer    = "health"

	webhookReadTimeout = 30 * time.Second
	webhookIdleTimeout = 120 * time.Second
	healthReadTimeout  = 5 * time.Second
	healthWriteTimeout = 10 * time.Second
	healthIdleTimeout  = 30 * time.Second
	readHeaderTimeout  = 5 * time.Second
	pprofTimeout       = 30 * time.Second
)

func main() {
	err := run()
	if err != nil {
		slog.Error("application error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return errors.Wrap(err, "failed to load config")
	}

	setupLogging(cfg.Logging)

	slog.Info("starting external-dns-openwrt-webhook",
		"version", Version,
		"revision", Gitsha,
		"openwrt_host", cfg.OpenWrt.Host,
		"owner_id", cfg.OpenWrt.OwnerID)

	if cfg.OpenWrt.SkipTLSVerify {
		slog.Warn("TLS certificate verification is disabled")
	}

	registry := prometheus.NewRegistry()
	dnsmetrics.Register(registry)

	domainFilter := endpoint.NewDomainFilterWithExclusions(cfg.DomainFilter.Filters, cfg.DomainFilter.ExcludeFilters)
	client := ubus.New(cfg.OpenWrt.Host, cfg.OpenWrt.Username, cfg.OpenWrt.Password, cfg.OpenWrt.SkipTLSVerify)
	prov := provider.New(client, cfg.OpenWrt.OwnerID, domainFilter)

	return serve(signalContext(), newServers(cfg, prov, domainFilter, registry), shutdownTimeout)
}

// signalContext is done at the first SIGINT or SIGTERM. A second one
// terminates the process at once instead of waiting for the shutdown.
func signalContext() context.Context {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	context.AfterFunc(ctx, stop)

	return ctx
}

// newServers returns the HTTP servers to run, keyed by name: the webhook API,
// health and metrics, and pprof when it is enabled.
func newServers(
	cfg *config.Config, prov provider.DNSProvider, filter *endpoint.DomainFilter, registry *prometheus.Registry,
) map[string]*http.Server {
	healthMux := http.NewServeMux()
	health.HandlerFromMux(healthserver.New(prov, registry), healthMux)

	servers := map[string]*http.Server{
		webhookServer: {
			Addr:              net.JoinHostPort(cfg.Server.Host, cfg.Server.Port),
			Handler:           middleware.Logging(webhookserver.Handler(prov, *filter)),
			ReadTimeout:       webhookReadTimeout,
			ReadHeaderTimeout: readHeaderTimeout,
			WriteTimeout:      cfg.Server.WriteTimeout,
			IdleTimeout:       webhookIdleTimeout,
			MaxHeaderBytes:    maxHeaderBytes,
		},
		healthServer: {
			Addr:              net.JoinHostPort(cfg.Health.Host, cfg.Health.Port),
			Handler:           middleware.Logging(healthMux, "/healthz", "/readyz", "/metrics"),
			ReadTimeout:       healthReadTimeout,
			ReadHeaderTimeout: readHeaderTimeout,
			WriteTimeout:      healthWriteTimeout,
			IdleTimeout:       healthIdleTimeout,
			MaxHeaderBytes:    maxHeaderBytes,
		},
	}

	if cfg.Debug.PprofEnabled {
		slog.Warn("pprof profiling enabled - DO NOT use in production", "port", cfg.Debug.PprofPort)

		pprofMux := http.NewServeMux()
		pprofMux.HandleFunc("/debug/pprof/", pprof.Index)
		pprofMux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
		pprofMux.HandleFunc("/debug/pprof/profile", pprof.Profile)
		pprofMux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
		pprofMux.HandleFunc("/debug/pprof/trace", pprof.Trace)

		servers["pprof"] = &http.Server{
			Addr:              net.JoinHostPort("127.0.0.1", cfg.Debug.PprofPort),
			Handler:           pprofMux,
			ReadHeaderTimeout: readHeaderTimeout,
			ReadTimeout:       pprofTimeout,
			WriteTimeout:      pprofTimeout,
			MaxHeaderBytes:    maxHeaderBytes,
		}
	}

	return servers
}

// serve runs the servers until one fails or ctx is done, then shuts them all
// down, giving each grace to finish its requests.
func serve(ctx context.Context, servers map[string]*http.Server, grace time.Duration) error {
	errChan := make(chan error, len(servers))

	for name, srv := range servers {
		go func() {
			slog.Info("starting server", "server", name, "address", srv.Addr)

			err := srv.ListenAndServe()
			if !errors.Is(err, http.ErrServerClosed) {
				errChan <- errors.Wrapf(err, "%s server failed", name)
			}
		}()
	}

	var err error

	select {
	case err = <-errChan:
	case <-ctx.Done():
		slog.Info("received shutdown signal")
	}

	var wg sync.WaitGroup

	for name, srv := range servers {
		wg.Go(func() {
			shutdown(context.WithoutCancel(ctx), name, srv, grace)
		})
	}

	wg.Wait()

	return err
}

// shutdown lets the webhook server finish a request for as long as its write
// timeout allows: external-dns exits when the connection of a request breaks.
func shutdown(ctx context.Context, name string, srv *http.Server, grace time.Duration) {
	if name == webhookServer {
		grace = max(grace, srv.WriteTimeout)
	}

	ctx, cancel := context.WithTimeout(ctx, grace)
	defer cancel()

	err := srv.Shutdown(ctx)
	if err != nil {
		slog.Error("server shutdown failed", "server", name, "error", err)
	}
}

func setupLogging(cfg config.LoggingConfig) {
	var level slog.Level

	switch cfg.Level {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	default:
		level = slog.LevelInfo
	}

	opts := &slog.HandlerOptions{Level: level}

	var handler slog.Handler = slog.NewJSONHandler(os.Stdout, opts)
	if cfg.Format == "text" {
		handler = slog.NewTextHandler(os.Stdout, opts)
	}

	slog.SetDefault(slog.New(handler))
}
