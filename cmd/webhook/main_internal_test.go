package main

import (
	"net"
	"net/http"
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/config"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/external-dns/endpoint"
)

func testServers(host string) map[string]*http.Server {
	cfg := &config.Config{
		Server: config.ServerConfig{Host: host, Port: "0"},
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
