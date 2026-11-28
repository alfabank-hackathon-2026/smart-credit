package config

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/ilyakaznacheev/cleanenv"
)

type Config struct {
	SettlementDemoNow          string `env:"AGENT_SETTLEMENT_DEMO_NOW"`
	PartnerClientPublicKeyPath string `env:"AGENT_PARTNER_CLIENT_PUBLIC_KEY_PATH"`
	PartnerClientKeyID         string `env:"AGENT_PARTNER_CLIENT_KEY_ID"`
	HTTP                       HTTPConfig
	JWT                        JWTConfig
	Database                   DatabaseConfig
	Outbox                     OutboxConfig
	Activation                 ActivationConfig
	Expiration                 ExpirationConfig
	Dispatch                   DispatchConfig
	ClientAccess               ClientAccessConfig
	KafkaBrokers               string        `env:"AGENT_KAFKA_BROKERS" env-default:"127.0.0.1:9092" validate:"required"`
	KafkaConsumerGroup         string        `env:"AGENT_KAFKA_CONSUMER_GROUP" env-default:"agent-service" validate:"required"`
	ReadinessTimeout           time.Duration `env:"AGENT_READINESS_TIMEOUT" env-default:"2s" validate:"gt=0,ltcsfield=HTTP.WriteTimeout"`
	ShutdownTimeout            time.Duration `env:"AGENT_SHUTDOWN_TIMEOUT" env-default:"10s" validate:"gt=0"`
}

type ClientAccessConfig struct {
	BaseURL        string        `env:"AGENT_CLIENT_SERVICE_URL" env-default:"http://127.0.0.1:8083" validate:"required,http_url"`
	Timeout        time.Duration `env:"AGENT_CLIENT_ACCESS_TIMEOUT" env-default:"2s" validate:"gt=0"`
	ReadTimeout    time.Duration `env:"AGENT_ASSIGNMENT_READ_TIMEOUT" env-default:"5s" validate:"gt=0"`
	PrivateKeyPath string        `env:"AGENT_SERVICE_JWT_PRIVATE_KEY_PATH"`
	KeyID          string        `env:"AGENT_SERVICE_JWT_KEY_ID"`
	Issuer         string        `env:"AGENT_SERVICE_JWT_ISSUER" env-default:"agent-service" validate:"required"`
}

type DispatchConfig struct {
	ReassignmentCooldown time.Duration `env:"AGENT_REASSIGNMENT_COOLDOWN" env-default:"3m" validate:"gt=0"`
	Capacity             int           `env:"AGENT_CAPACITY" env-default:"5" validate:"gt=0"`
	OfferTTL             time.Duration `env:"AGENT_OFFER_TTL" env-default:"5m" validate:"gt=0"`
	RetryDelay           time.Duration `env:"AGENT_DISPATCH_RETRY_DELAY" env-default:"5s" validate:"gt=0"`
	PollInterval         time.Duration `env:"AGENT_DISPATCH_POLL_INTERVAL" env-default:"1s" validate:"gt=0"`
	OperationTimeout     time.Duration `env:"AGENT_DISPATCH_OPERATION_TIMEOUT" env-default:"5s" validate:"gt=0"`
}

type ActivationConfig struct {
	PollInterval     time.Duration `env:"AGENT_ACTIVATION_POLL_INTERVAL" env-default:"1s" validate:"gt=0"`
	OperationTimeout time.Duration `env:"AGENT_ACTIVATION_OPERATION_TIMEOUT" env-default:"10s" validate:"gt=0"`
	LeaseDuration    time.Duration `env:"AGENT_ACTIVATION_LEASE_DURATION" env-default:"30s" validate:"gt=0"`
	RetryDelay       time.Duration `env:"AGENT_ACTIVATION_RETRY_DELAY" env-default:"2s" validate:"gt=0"`
}

type ExpirationConfig struct {
	PollInterval     time.Duration `env:"AGENT_EXPIRATION_POLL_INTERVAL" env-default:"1s" validate:"gt=0"`
	OperationTimeout time.Duration `env:"AGENT_EXPIRATION_OPERATION_TIMEOUT" env-default:"5s" validate:"gt=0"`
}

type OutboxConfig struct {
	PollInterval     time.Duration `env:"AGENT_OUTBOX_POLL_INTERVAL" env-default:"500ms" validate:"gt=0"`
	OperationTimeout time.Duration `env:"AGENT_OUTBOX_OPERATION_TIMEOUT" env-default:"15s" validate:"gt=0"`
	FinishTimeout    time.Duration `env:"AGENT_OUTBOX_FINISH_TIMEOUT" env-default:"5s" validate:"gt=0"`
	LeaseDuration    time.Duration `env:"AGENT_OUTBOX_LEASE_DURATION" env-default:"30s" validate:"gt=0"`
	RetryDelay       time.Duration `env:"AGENT_OUTBOX_RETRY_DELAY" env-default:"2s" validate:"gt=0"`
}

type JWTConfig struct {
	JWKSURL  string        `env:"AGENT_JWKS_URL" env-default:"http://127.0.0.1:8082/.well-known/jwks.json" validate:"required,http_url"`
	Issuer   string        `env:"AGENT_JWT_ISSUER" env-default:"smart-credit-auth" validate:"required"`
	Audience string        `env:"AGENT_JWT_AUDIENCE" env-default:"smart-credit" validate:"required"`
	Timeout  time.Duration `env:"AGENT_JWKS_TIMEOUT" env-default:"2s" validate:"gt=0"`
	CacheTTL time.Duration `env:"AGENT_JWKS_CACHE_TTL" env-default:"5m" validate:"gt=0"`
}

type HTTPConfig struct {
	Address           string        `env:"AGENT_HTTP_ADDR" env-default:":8084" validate:"required"`
	ReadHeaderTimeout time.Duration `env:"AGENT_HTTP_READ_HEADER_TIMEOUT" env-default:"5s" validate:"gt=0"`
	ReadTimeout       time.Duration `env:"AGENT_HTTP_READ_TIMEOUT" env-default:"10s" validate:"gt=0"`
	WriteTimeout      time.Duration `env:"AGENT_HTTP_WRITE_TIMEOUT" env-default:"10s" validate:"gt=0"`
	IdleTimeout       time.Duration `env:"AGENT_HTTP_IDLE_TIMEOUT" env-default:"60s" validate:"gt=0"`
	MaxHeaderBytes    int           `env:"AGENT_HTTP_MAX_HEADER_BYTES" env-default:"1048576" validate:"gt=0"`
}

type DatabaseConfig struct {
	URL               string        `env:"AGENT_DATABASE_URL" env-required:"true" validate:"required"`
	ConnectTimeout    time.Duration `env:"AGENT_DB_CONNECT_TIMEOUT" env-default:"5s" validate:"gt=0"`
	MaxConnections    int32         `env:"AGENT_DB_MAX_CONNS" env-default:"10" validate:"gt=0"`
	MinConnections    int32         `env:"AGENT_DB_MIN_CONNS" env-default:"0" validate:"gte=0,ltefield=MaxConnections"`
	MaxConnLifetime   time.Duration `env:"AGENT_DB_MAX_CONN_LIFETIME" env-default:"30m" validate:"gt=0"`
	MaxConnIdleTime   time.Duration `env:"AGENT_DB_MAX_CONN_IDLE_TIME" env-default:"5m" validate:"gt=0"`
	HealthCheckPeriod time.Duration `env:"AGENT_DB_HEALTH_CHECK_PERIOD" env-default:"30s" validate:"gt=0"`
}

func Load() (Config, error) {
	var cfg Config

	if err := cleanenv.ReadEnv(&cfg); err != nil {
		return Config{}, errors.New("invalid or missing agent-service environment setting")
	}

	if err := validator.New(validator.WithRequiredStructEnabled()).Struct(cfg); err != nil {
		return Config{}, errors.New("invalid agent-service configuration limits")
	}
	if cfg.Dispatch.OfferTTL < time.Microsecond || cfg.Dispatch.RetryDelay < time.Microsecond ||
		cfg.Dispatch.ReassignmentCooldown < time.Microsecond {
		return Config{}, errors.New("agent dispatch offer TTL, retry delay and reassignment cooldown must be at least one microsecond")
	}
	if cfg.ClientAccess.ReadTimeout >= cfg.HTTP.WriteTimeout || cfg.ClientAccess.Timeout > cfg.ClientAccess.ReadTimeout {
		return Config{}, errors.New("agent access deadlines must fit within the assignment read and HTTP write timeouts")
	}
	if err := validateOutbox(cfg.Outbox, cfg.ShutdownTimeout); err != nil {
		return Config{}, err
	}
	if cfg.Activation.RetryDelay < time.Microsecond ||
		cfg.Activation.LeaseDuration-cfg.Activation.OperationTimeout <= time.Second {
		return Config{}, errors.New("activation retry must be at least one microsecond and lease must cover the operation timeout with overhead")
	}
	accessURL, err := url.Parse(cfg.ClientAccess.BaseURL)
	if err != nil || accessURL.User != nil || accessURL.RawQuery != "" || accessURL.Fragment != "" ||
		(accessURL.Path != "" && accessURL.Path != "/") {
		return Config{}, errors.New("AGENT_CLIENT_SERVICE_URL must be an HTTP origin without credentials, path, query or fragment")
	}
	if (cfg.ClientAccess.PrivateKeyPath == "") != (cfg.ClientAccess.KeyID == "") {
		return Config{}, errors.New("agent service JWT private key path and key ID must be configured together")
	}

	parsed, err := url.Parse(cfg.Database.URL)

	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Hostname() == "" || parsed.Path == "" || parsed.Path == "/" {
		return Config{}, errors.New("AGENT_DATABASE_URL must be a postgres URL with host and database name")
	}

	if !validAddress(cfg.HTTP.Address, false) {
		return Config{}, errors.New("AGENT_HTTP_ADDR must contain a valid host:port address")
	}

	if strings.TrimSpace(cfg.KafkaConsumerGroup) == "" {
		return Config{}, errors.New("AGENT_KAFKA_CONSUMER_GROUP is required")
	}
	for _, broker := range strings.Split(cfg.KafkaBrokers, ",") {
		if !validAddress(strings.TrimSpace(broker), true) {
			return Config{}, errors.New("AGENT_KAFKA_BROKERS must contain host:port addresses")
		}
	}

	if cfg.SettlementDemoNow != "" {
		if _, err := time.Parse(time.RFC3339, cfg.SettlementDemoNow); err != nil {
			return Config{}, errors.New("AGENT_SETTLEMENT_DEMO_NOW must be RFC3339")
		}
	}
	return cfg, nil
}

func validAddress(value string, requireHost bool) bool {
	host, port, err := net.SplitHostPort(value)

	if err != nil || (requireHost && strings.TrimSpace(host) == "") {
		return false
	}
	number, err := strconv.Atoi(port)

	return err == nil && number > 0 && number <= 65535
}

func validateOutbox(cfg OutboxConfig, shutdown time.Duration) error {
	if cfg.OperationTimeout < time.Second {
		return errors.New("outbox publish timeout must be at least one second")
	}

	if cfg.RetryDelay < time.Microsecond {
		return errors.New("outbox retry delay must be at least one microsecond")
	}

	remaining := cfg.LeaseDuration - cfg.OperationTimeout
	if remaining <= cfg.FinishTimeout || remaining-cfg.FinishTimeout <= time.Second {
		return errors.New("outbox lease must cover publishing, request overhead and acknowledgement")
	}

	if cfg.FinishTimeout >= shutdown {
		return errors.New("outbox finish timeout must fit within shutdown timeout")
	}

	return nil
}
