package config_test

import (
	"testing"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv("WEBHOOK_OPENWRT_HOST", "https://192.0.2.1")
	t.Setenv("WEBHOOK_OPENWRT_USERNAME", "external-dns")
	t.Setenv("WEBHOOK_OPENWRT_PASSWORD", "secret")
}

//nolint:paralleltest // t.Setenv cannot be combined with t.Parallel
func TestLoad_Defaults(t *testing.T) {
	setRequired(t)

	cfg, err := config.Load()

	require.NoError(t, err)
	assert.Equal(t, "https://192.0.2.1", cfg.OpenWrt.Host)
	assert.Equal(t, "external-dns", cfg.OpenWrt.Username)
	assert.Equal(t, "secret", cfg.OpenWrt.Password)
	assert.Equal(t, "external-dns", cfg.OpenWrt.OwnerID)
	assert.False(t, cfg.OpenWrt.SkipTLSVerify)
	assert.Equal(t, "localhost", cfg.Server.Host)
	assert.Equal(t, "8888", cfg.Server.Port)
	assert.Empty(t, cfg.DomainFilter.Filters)
	assert.Empty(t, cfg.DomainFilter.ExcludeFilters)
}

func TestLoad_RequiredVariables(t *testing.T) {
	for _, missing := range []string{"WEBHOOK_OPENWRT_HOST", "WEBHOOK_OPENWRT_USERNAME", "WEBHOOK_OPENWRT_PASSWORD"} {
		t.Run(missing, func(t *testing.T) {
			setRequired(t)
			t.Setenv(missing, "")

			_, err := config.Load()

			require.ErrorContains(t, err, missing)
		})
	}
}

func TestLoad_OverridesFromEnvironment(t *testing.T) {
	setRequired(t)
	t.Setenv("WEBHOOK_OPENWRT_SKIP_TLS_VERIFY", "true")
	t.Setenv("WEBHOOK_OPENWRT_OWNER_ID", "cluster-a")
	t.Setenv("WEBHOOK_DOMAIN_FILTER", "example.com,example.org")
	t.Setenv("WEBHOOK_EXCLUDE_DOMAIN_FILTER", "internal.example.com")

	cfg, err := config.Load()

	require.NoError(t, err)
	assert.True(t, cfg.OpenWrt.SkipTLSVerify)
	assert.Equal(t, "cluster-a", cfg.OpenWrt.OwnerID)
	assert.Equal(t, []string{"example.com", "example.org"}, cfg.DomainFilter.Filters)
	assert.Equal(t, []string{"internal.example.com"}, cfg.DomainFilter.ExcludeFilters)
}
