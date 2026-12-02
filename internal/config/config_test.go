package config_test

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lexfrei/external-dns-openwrt-webhook/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	envHost     = "WEBHOOK_OPENWRT_HOST"
	envUsername = "WEBHOOK_OPENWRT_USERNAME"
	envPassword = "WEBHOOK_OPENWRT_PASSWORD" //nolint:gosec // a variable name, not a credential

	envWriteTimeout = "WEBHOOK_SERVER_WRITE_TIMEOUT"

	routerURL    = "https://192.0.2.1"
	defaultOwner = "external-dns"
	password     = "secret"
	enabled      = "true"
	excluded     = "internal.example.com"
)

// setting is one row of the configuration contract: the variable operators
// set, its default, and the field it lands in. want is the parsed value when
// it differs from value.
type setting struct {
	env   string
	def   any
	value string
	want  any
	field func(cfg *config.Config) any
}

// contract lists every environment variable the webhook reads. A renamed
// variable or a changed default breaks every deployment that relies on it.
func contract() []setting {
	return []setting{
		{envHost, nil, routerURL, nil, func(c *config.Config) any { return c.OpenWrt.Host }},
		{envUsername, nil, "dns-user", nil, func(c *config.Config) any { return c.OpenWrt.Username }},
		{envPassword, nil, "other-secret", nil, func(c *config.Config) any { return c.OpenWrt.Password }},
		{"WEBHOOK_OPENWRT_SKIP_TLS_VERIFY", false, enabled, true, func(c *config.Config) any { return c.OpenWrt.SkipTLSVerify }},
		{"WEBHOOK_OPENWRT_OWNER_ID", defaultOwner, "cluster-a", nil, func(c *config.Config) any { return c.OpenWrt.OwnerID }},
		{"WEBHOOK_DOMAIN_FILTER", []string(nil), "example.com,example.org", []string{"example.com", "example.org"}, func(c *config.Config) any { return c.DomainFilter.Filters }},
		{"WEBHOOK_EXCLUDE_DOMAIN_FILTER", []string(nil), excluded, []string{excluded}, func(c *config.Config) any { return c.DomainFilter.ExcludeFilters }},
		{"WEBHOOK_SERVER_HOST", "localhost", "::", nil, func(c *config.Config) any { return c.Server.Host }},
		{"WEBHOOK_SERVER_PORT", "8888", "9888", nil, func(c *config.Config) any { return c.Server.Port }},
		{envWriteTimeout, 150 * time.Second, "5m", 5 * time.Minute, func(c *config.Config) any { return c.Server.WriteTimeout }},
		{"WEBHOOK_HEALTH_HOST", "0.0.0.0", "127.0.0.1", nil, func(c *config.Config) any { return c.Health.Host }},
		{"WEBHOOK_HEALTH_PORT", "8080", "9080", nil, func(c *config.Config) any { return c.Health.Port }},
		{"WEBHOOK_LOGGING_LEVEL", "info", "warn", nil, func(c *config.Config) any { return c.Logging.Level }},
		{"WEBHOOK_LOGGING_FORMAT", "json", "text", nil, func(c *config.Config) any { return c.Logging.Format }},
		{"WEBHOOK_DEBUG_PPROF_ENABLED", false, enabled, true, func(c *config.Config) any { return c.Debug.PprofEnabled }},
		{"WEBHOOK_DEBUG_PPROF_PORT", "6060", "7070", nil, func(c *config.Config) any { return c.Debug.PprofPort }},
	}
}

func setRequired(t *testing.T) {
	t.Helper()
	t.Setenv(envHost, routerURL)
	t.Setenv(envUsername, defaultOwner)
	t.Setenv(envPassword, password)
}

//nolint:paralleltest // t.Setenv cannot be combined with t.Parallel
func TestLoad_EnvironmentContractDefaults(t *testing.T) {
	setRequired(t)

	cfg, err := config.Load()
	require.NoError(t, err)

	for _, row := range contract() {
		if row.def == nil {
			continue
		}

		assert.Equal(t, row.def, row.field(cfg), row.env)
	}
}

func TestLoad_EnvironmentContractVariables(t *testing.T) {
	for _, row := range contract() {
		t.Run(row.env, func(t *testing.T) {
			setRequired(t)
			t.Setenv(row.env, row.value)

			cfg, err := config.Load()
			require.NoError(t, err)

			want := row.want
			if want == nil {
				want = row.value
			}

			assert.Equal(t, want, row.field(cfg))
		})
	}
}

// Kubernetes injects <SERVICE>_PORT and similar variables for every Service in
// the namespace; a name outside the contract must not reach the config.
func TestLoad_IgnoresVariablesOutsideTheContract(t *testing.T) {
	setRequired(t)
	t.Setenv("SERVER_PORT", "tcp://192.0.2.20:80")
	t.Setenv("HEALTH_PORT", "tcp://192.0.2.21:80")
	t.Setenv("OPENWRT_OWNER_ID", "intruder")
	t.Setenv("LOGGING_LEVEL", "error")

	cfg, err := config.Load()

	require.NoError(t, err)
	assert.Equal(t, "8888", cfg.Server.Port)
	assert.Equal(t, "8080", cfg.Health.Port)
	assert.Equal(t, defaultOwner, cfg.OpenWrt.OwnerID)
	assert.Equal(t, "info", cfg.Logging.Level)
}

func TestLoad_RequiredVariables(t *testing.T) {
	for _, missing := range []string{envHost, envUsername, envPassword} {
		t.Run(missing, func(t *testing.T) {
			setRequired(t)
			t.Setenv(missing, "")

			_, err := config.Load()

			require.ErrorContains(t, err, missing)
		})
	}
}

// The install examples set each external-dns client timeout to 60s; the
// webhook must keep writing a response after the client's 120s budget, or it
// cuts off an answer external-dns still waits for.
//
//nolint:paralleltest // t.Setenv cannot be combined with t.Parallel
func TestLoad_DefaultWriteTimeoutExceedsDocumentedClientBudget(t *testing.T) {
	setRequired(t)

	cfg, err := config.Load()
	require.NoError(t, err)

	assert.Greater(t, cfg.Server.WriteTimeout, 120*time.Second)
}

// The value may come from the environment or the config file, so the error
// names both, and keeps the parse error that says what is wrong with it.
func TestLoad_RejectsInvalidWriteTimeout(t *testing.T) {
	for value, cause := range map[string]string{
		"soon": `invalid duration "soon"`,
		"300":  `missing unit in duration "300"`,
		"0s":   `got "0s"`,
		"-1m":  `got "-1m"`,
	} {
		t.Run(value, func(t *testing.T) {
			setRequired(t)
			t.Setenv(envWriteTimeout, value)

			_, err := config.Load()

			require.ErrorContains(t, err, envWriteTimeout)
			require.ErrorContains(t, err, "server.write_timeout")
			require.ErrorContains(t, err, cause)
		})
	}
}

// Operators configure the webhook from the environment variable reference;
// a variable missing there is unusable, one missing here is a dead promise.
func TestEnvironmentReferenceMatchesContract(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("../../docs/configuration/environment.md")
	require.NoError(t, err)

	matches := regexp.MustCompile("(?m)^\\| `(WEBHOOK_[A-Z_]+)` \\|").FindAllStringSubmatch(string(raw), -1)
	documented := make([]string, 0, len(matches))

	for _, match := range matches {
		documented = append(documented, match[1])
	}

	declared := make([]string, 0, len(contract()))

	for _, row := range contract() {
		declared = append(declared, row.env)
	}

	slices.Sort(documented)
	slices.Sort(declared)
	assert.Equal(t, declared, documented)
}

// An empty owner ID would mark the provider's sections with an empty
// external_dns option. viper treats an empty variable as unset, but a config
// file can still set the empty string.
func TestLoad_RejectsEmptyOwnerIDFromConfigFile(t *testing.T) {
	setRequired(t)
	t.Setenv("WEBHOOK_OPENWRT_OWNER_ID", "")

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte("openwrt:\n  owner_id: \"\"\n"), 0o600))
	t.Chdir(dir)

	_, err := config.Load()

	require.ErrorContains(t, err, "WEBHOOK_OPENWRT_OWNER_ID")
}

// The owner ID is written to every section the provider creates and compared
// byte for byte on every read; a value encoding/json cannot carry unchanged
// (invalid UTF-8 becomes U+FFFD) would never match, and the provider would
// add the same sections on every sync.
func TestLoad_OwnerIDCharset(t *testing.T) {
	for value, valid := range map[string]bool{
		"external-dns":          true,
		"Cluster-A.prod_01":     true,
		strings.Repeat("a", 63): true,
		strings.Repeat("a", 64): false,
		"owner\xff":             false,
		"owner\nid":             false,
		"owner\"id":             false,
		"owner id":              false,
		"owner/id":              false,
		"ü-owner":               false,
	} {
		t.Run(value, func(t *testing.T) {
			setRequired(t)
			t.Setenv("WEBHOOK_OPENWRT_OWNER_ID", value)

			cfg, err := config.Load()

			if valid {
				require.NoError(t, err)
				assert.Equal(t, value, cfg.OpenWrt.OwnerID)

				return
			}

			require.ErrorContains(t, err, "WEBHOOK_OPENWRT_OWNER_ID")
		})
	}
}
