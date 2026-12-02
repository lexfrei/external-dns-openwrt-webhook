package main

import (
	"bytes"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/config"
	"github.com/lexfrei/external-dns-openwrt-webhook/internal/healthserver"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
)

func TestNewServers_WriteTimeoutFromConfig(t *testing.T) {
	t.Parallel()

	servers := testServers("localhost")

	require.Equal(t, 7*time.Minute, servers["webhook"].WriteTimeout)
	require.Equal(t, healthWriteTimeout, servers["health"].WriteTimeout)
}

func TestNewServers_ReadinessCheckEndsBeforeHealthWriteTimeout(t *testing.T) {
	t.Parallel()

	require.GreaterOrEqual(t, healthWriteTimeout-healthserver.ReadinessCheckTimeout, time.Second)
}

func testServers(host string) map[string]*http.Server {
	cfg := &config.Config{
		Server: config.ServerConfig{Host: host, Port: "0", WriteTimeout: 7 * time.Minute},
		Health: config.HealthConfig{Host: host, Port: "0"},
		Debug:  config.DebugConfig{PprofEnabled: true, PprofPort: "0"},
	}

	return newServers(cfg, nil, endpoint.NewDomainFilter(nil), prometheus.NewRegistry())
}

func TestNewServers_BindToIPv6Address(t *testing.T) {
	t.Parallel()

	for name, srv := range testServers("::1") {
		listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", srv.Addr)
		require.NoError(t, err, "%s server address %q", name, srv.Addr)
		require.NoError(t, listener.Close())
	}
}

// Probes and scrapes arrive every few seconds; at info they would bury
// every other log line.
//
//nolint:paralleltest // replaces the process-wide slog default
func TestNewServers_HealthRequestsLogAtDebug(t *testing.T) {
	var buf bytes.Buffer

	previous := slog.Default()

	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	handler := testServers("localhost")["health"].Handler

	for _, path := range []string{"/healthz", "/metrics"} {
		buf.Reset()
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody))
		require.Contains(t, buf.String(), `"level":"DEBUG","msg":"request"`, path)
	}
}
