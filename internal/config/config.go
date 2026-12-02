package config

import (
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/cockroachdb/errors"
	"github.com/spf13/viper"
)

type OpenWrtConfig struct {
	Host          string `mapstructure:"host"`
	Username      string `mapstructure:"username"`
	Password      string `json:"-"                       mapstructure:"password"`
	SkipTLSVerify bool   `mapstructure:"skip_tls_verify"`
	OwnerID       string `mapstructure:"owner_id"`
}

type ServerConfig struct {
	Host string `mapstructure:"host"`
	Port string `mapstructure:"port"`

	// WriteTimeout bounds how long the webhook API may take to answer one
	// request; it must exceed external-dns's read plus write timeout.
	WriteTimeout time.Duration `mapstructure:"-"`
}

type HealthConfig struct {
	Host string `mapstructure:"host"`
	Port string `mapstructure:"port"`
}

type DomainFilterConfig struct {
	Filters        []string `mapstructure:"filters"`
	ExcludeFilters []string `mapstructure:"exclude_filters"`
}

type LoggingConfig struct {
	Level  string `mapstructure:"level"`
	Format string `mapstructure:"format"`
}

type DebugConfig struct {
	PprofEnabled bool   `mapstructure:"pprof_enabled"`
	PprofPort    string `mapstructure:"pprof_port"`
}

type Config struct {
	OpenWrt      OpenWrtConfig      `mapstructure:"openwrt"`
	Server       ServerConfig       `mapstructure:"server"`
	Health       HealthConfig       `mapstructure:"health"`
	DomainFilter DomainFilterConfig `mapstructure:"domain_filter"`
	Logging      LoggingConfig      `mapstructure:"logging"`
	Debug        DebugConfig        `mapstructure:"debug"`
}

const (
	envHost      = "WEBHOOK_OPENWRT_HOST"
	envUsername  = "WEBHOOK_OPENWRT_USERNAME"
	envPassword  = "WEBHOOK_OPENWRT_PASSWORD" //nolint:gosec // a variable name, not a credential
	envPprofPort = "WEBHOOK_DEBUG_PPROF_PORT"
	envOwnerID   = "WEBHOOK_OPENWRT_OWNER_ID"

	envWriteTimeout = "WEBHOOK_SERVER_WRITE_TIMEOUT"
	keyWriteTimeout = "server.write_timeout"

	maxOwnerIDLength = 63
)

// environment is the configuration contract: every variable the webhook
// reads, the key it sets and the key's default. Nothing else in the
// environment is read, because Kubernetes injects variables such as
// SERVER_PORT for every Service in the namespace.
func environment() []struct {
	key, env string
	def      any
} {
	return []struct {
		key, env string
		def      any
	}{
		{"openwrt.host", envHost, nil},
		{"openwrt.username", envUsername, nil},
		{"openwrt.password", envPassword, nil},
		{"openwrt.skip_tls_verify", "WEBHOOK_OPENWRT_SKIP_TLS_VERIFY", false},
		{"openwrt.owner_id", envOwnerID, "external-dns"},
		{"domain_filter.filters", "WEBHOOK_DOMAIN_FILTER", nil},
		{"domain_filter.exclude_filters", "WEBHOOK_EXCLUDE_DOMAIN_FILTER", nil},
		{"server.host", "WEBHOOK_SERVER_HOST", "localhost"},
		{"server.port", "WEBHOOK_SERVER_PORT", "8888"},
		{keyWriteTimeout, envWriteTimeout, "150s"},
		{"health.host", "WEBHOOK_HEALTH_HOST", "0.0.0.0"},
		{"health.port", "WEBHOOK_HEALTH_PORT", "8080"},
		{"logging.level", "WEBHOOK_LOGGING_LEVEL", "info"},
		{"logging.format", "WEBHOOK_LOGGING_FORMAT", "json"},
		{"debug.pprof_enabled", "WEBHOOK_DEBUG_PPROF_ENABLED", false},
		{"debug.pprof_port", envPprofPort, "6060"},
	}
}

// Load reads the configuration from the environment and an optional config file.
func Load() (*Config, error) {
	viperConfig := viper.New()

	for _, variable := range environment() {
		if variable.def != nil {
			viperConfig.SetDefault(variable.key, variable.def)
		}

		err := viperConfig.BindEnv(variable.key, variable.env)
		if err != nil {
			return nil, errors.Wrapf(err, "failed to bind %s", variable.env)
		}
	}

	viperConfig.SetConfigName("config")
	viperConfig.SetConfigType("yaml")
	viperConfig.AddConfigPath(".")
	viperConfig.AddConfigPath("/etc/external-dns-openwrt-webhook/")
	viperConfig.AddConfigPath("$HOME/.external-dns-openwrt-webhook/")

	err := viperConfig.ReadInConfig()
	if err != nil {
		var configFileNotFoundError viper.ConfigFileNotFoundError
		if !errors.As(err, &configFileNotFoundError) {
			return nil, errors.Wrap(err, "failed to read config file")
		}
	}

	var cfg Config

	err = viperConfig.Unmarshal(&cfg)
	if err != nil {
		return nil, errors.Wrap(err, "failed to unmarshal config")
	}

	rawWriteTimeout := viperConfig.GetString(keyWriteTimeout)

	cfg.Server.WriteTimeout, err = time.ParseDuration(rawWriteTimeout)
	if err == nil && cfg.Server.WriteTimeout <= 0 {
		err = errors.Errorf("got %q", rawWriteTimeout)
	}

	if err != nil {
		return nil, errors.Wrapf(err, "%s (%s in the config file) must be a positive duration such as 150s",
			envWriteTimeout, keyWriteTimeout)
	}

	err = validate(&cfg)
	if err != nil {
		return nil, err
	}

	return &cfg, nil
}

func validate(cfg *Config) error {
	required := map[string]string{
		envHost:     cfg.OpenWrt.Host,
		envUsername: cfg.OpenWrt.Username,
		envPassword: cfg.OpenWrt.Password,
	}

	for _, name := range slices.Sorted(maps.Keys(required)) {
		if required[name] == "" {
			return errors.Errorf("%s is required", name)
		}
	}

	if !isOwnerID(cfg.OpenWrt.OwnerID) {
		return errors.Errorf("%s must be 1 to %d ASCII letters, digits, '.', '_' or '-', got %q",
			envOwnerID, maxOwnerIDLength, cfg.OpenWrt.OwnerID)
	}

	if cfg.Debug.PprofEnabled {
		port, err := strconv.Atoi(cfg.Debug.PprofPort)
		if err != nil {
			return errors.Errorf("%s must be a valid number, got: %s", envPprofPort, cfg.Debug.PprofPort)
		}

		if port < 1024 || port > 65535 {
			return errors.Errorf("%s must be between 1024 and 65535, got: %d", envPprofPort, port)
		}
	}

	return nil
}

// isOwnerID is the charset the ownership contract allows. uci and rpcd store
// any valid UTF-8 verbatim, but the ID is compared byte for byte on every
// read, and an ID that is not valid UTF-8 cannot be written to the router as
// given; a short ASCII ID also reads unambiguously in uci show and in a shell.
func isOwnerID(ownerID string) bool {
	if ownerID == "" || len(ownerID) > maxOwnerIDLength {
		return false
	}

	for _, char := range []byte(ownerID) {
		valid := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' ||
			char == '.' || char == '_' || char == '-'
		if !valid {
			return false
		}
	}

	return true
}
