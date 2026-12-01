package config

import (
	"maps"
	"slices"
	"strconv"
	"strings"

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

// Load loads configuration from environment variables and config files.
func Load() (*Config, error) {
	viperConfig := viper.New()

	viperConfig.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	viperConfig.AutomaticEnv()

	// Set defaults
	setDefaults(viperConfig)

	// Explicitly bind environment variables with hardcoded WEBHOOK_ prefix
	// AutomaticEnv() doesn't automatically bind nested keys
	_ = viperConfig.BindEnv("openwrt.host", "WEBHOOK_OPENWRT_HOST")
	_ = viperConfig.BindEnv("openwrt.username", "WEBHOOK_OPENWRT_USERNAME")
	_ = viperConfig.BindEnv("openwrt.password", "WEBHOOK_OPENWRT_PASSWORD")
	_ = viperConfig.BindEnv("openwrt.skip_tls_verify", "WEBHOOK_OPENWRT_SKIP_TLS_VERIFY")
	_ = viperConfig.BindEnv("openwrt.owner_id", "WEBHOOK_OPENWRT_OWNER_ID")
	_ = viperConfig.BindEnv("domain_filter.filters", "WEBHOOK_DOMAIN_FILTER")
	_ = viperConfig.BindEnv("domain_filter.exclude_filters", "WEBHOOK_EXCLUDE_DOMAIN_FILTER")
	_ = viperConfig.BindEnv("server.host", "WEBHOOK_SERVER_HOST")
	_ = viperConfig.BindEnv("server.port", "WEBHOOK_SERVER_PORT")
	_ = viperConfig.BindEnv("health.host", "WEBHOOK_HEALTH_HOST")
	_ = viperConfig.BindEnv("health.port", "WEBHOOK_HEALTH_PORT")
	_ = viperConfig.BindEnv("logging.level", "WEBHOOK_LOGGING_LEVEL")
	_ = viperConfig.BindEnv("logging.format", "WEBHOOK_LOGGING_FORMAT")
	_ = viperConfig.BindEnv("debug.pprof_enabled", "WEBHOOK_DEBUG_PPROF_ENABLED")
	_ = viperConfig.BindEnv("debug.pprof_port", "WEBHOOK_DEBUG_PPROF_PORT")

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

	err = validate(&cfg)
	if err != nil {
		return nil, err
	}

	return &cfg, nil
}

func validate(cfg *Config) error {
	required := map[string]string{
		"WEBHOOK_OPENWRT_HOST":     cfg.OpenWrt.Host,
		"WEBHOOK_OPENWRT_USERNAME": cfg.OpenWrt.Username,
		"WEBHOOK_OPENWRT_PASSWORD": cfg.OpenWrt.Password,
	}

	for _, name := range slices.Sorted(maps.Keys(required)) {
		if required[name] == "" {
			return errors.Errorf("%s is required", name)
		}
	}

	if cfg.Debug.PprofEnabled {
		port, err := strconv.Atoi(cfg.Debug.PprofPort)
		if err != nil {
			return errors.Errorf("WEBHOOK_DEBUG_PPROF_PORT must be a valid number, got: %s", cfg.Debug.PprofPort)
		}

		if port < 1024 || port > 65535 {
			return errors.Errorf("WEBHOOK_DEBUG_PPROF_PORT must be between 1024 and 65535, got: %d", port)
		}
	}

	return nil
}

// setDefaults sets default configuration values.
func setDefaults(viperConfig *viper.Viper) {
	viperConfig.SetDefault("openwrt.skip_tls_verify", false)
	viperConfig.SetDefault("openwrt.owner_id", "external-dns")

	// Server defaults
	viperConfig.SetDefault("server.host", "localhost")
	viperConfig.SetDefault("server.port", "8888")

	// Health defaults (metrics and probes exposed for external monitoring)
	viperConfig.SetDefault("health.host", "0.0.0.0")
	viperConfig.SetDefault("health.port", "8080")

	// Logging defaults
	viperConfig.SetDefault("logging.level", "info")
	viperConfig.SetDefault("logging.format", "json")

	// Debug defaults
	viperConfig.SetDefault("debug.pprof_enabled", false)
	viperConfig.SetDefault("debug.pprof_port", "6060")
}
