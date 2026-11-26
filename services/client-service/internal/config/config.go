package config

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-playground/validator/v10"
	"github.com/ilyakaznacheev/cleanenv"
)

type Config struct {
	AssistantTarget string `env:"CLIENT_ASSISTANT_TARGET" env-default:""`
	JWT             JWTConfig
	HTTP            HTTPConfig
	Database        DatabaseConfig
	// DocumentStoragePath is used only by the one-off migration command.
	DocumentStoragePath string `env:"CLIENT_DOCUMENT_STORAGE_PATH" env-default:".data/client-documents"`
	S3                  S3Config
	KafkaBrokers        string        `env:"CLIENT_KAFKA_BROKERS" env-default:"127.0.0.1:9092" validate:"required"`
	KafkaConsumerGroup  string        `env:"CLIENT_KAFKA_CONSUMER_GROUP" env-default:"client-service" validate:"required"`
	ReadinessTimeout    time.Duration `env:"CLIENT_READINESS_TIMEOUT" env-required:"true" validate:"gt=0,ltcsfield=HTTP.WriteTimeout"`
	ShutdownTimeout     time.Duration `env:"CLIENT_SHUTDOWN_TIMEOUT" env-required:"true" validate:"gt=0"`
}

type JWTConfig struct {
	JWKSURL  string        `env:"CLIENT_JWKS_URL" env-default:"http://127.0.0.1:8082/.well-known/jwks.json" validate:"required,http_url"`
	Issuer   string        `env:"CLIENT_JWT_ISSUER" env-default:"smart-credit-auth" validate:"required"`
	Audience string        `env:"CLIENT_JWT_AUDIENCE" env-default:"smart-credit" validate:"required"`
	Timeout  time.Duration `env:"CLIENT_JWKS_TIMEOUT" env-default:"2s" validate:"gt=0"`
	CacheTTL time.Duration `env:"CLIENT_JWKS_CACHE_TTL" env-default:"5m" validate:"gt=0"`
}

// S3Config points the service at a private S3-compatible bucket. Runtime
// always uses S3; the local filesystem is not a fallback.
type S3Config struct {
	Endpoint     string        `env:"CLIENT_S3_ENDPOINT" env-required:"true" validate:"required,http_url"`
	Region       string        `env:"CLIENT_S3_REGION" env-default:"us-east-1" validate:"required"`
	Bucket       string        `env:"CLIENT_S3_BUCKET" env-required:"true" validate:"required"`
	AccessKey    string        `env:"CLIENT_S3_ACCESS_KEY" env-required:"true" validate:"required"`
	SecretKey    string        `env:"CLIENT_S3_SECRET_KEY" env-required:"true" validate:"required"`
	UsePathStyle bool          `env:"CLIENT_S3_USE_PATH_STYLE" env-default:"true"`
	ChecksumMode string        `env:"CLIENT_S3_CHECKSUM_MODE" env-default:"sha256" validate:"oneof=sha256 md5 off"`
	Timeout      time.Duration `env:"CLIENT_S3_TIMEOUT" env-default:"10s" validate:"gt=0"`
	MaxAttempts  int           `env:"CLIENT_S3_MAX_ATTEMPTS" env-default:"3" validate:"gt=0,lte=10"`
}

type HTTPConfig struct {
	Address           string        `env:"CLIENT_HTTP_ADDR" env-required:"true" validate:"required"`
	ReadHeaderTimeout time.Duration `env:"CLIENT_HTTP_READ_HEADER_TIMEOUT" env-required:"true" validate:"gt=0"`
	ReadTimeout       time.Duration `env:"CLIENT_HTTP_READ_TIMEOUT" env-required:"true" validate:"gt=0"`
	WriteTimeout      time.Duration `env:"CLIENT_HTTP_WRITE_TIMEOUT" env-required:"true" validate:"gt=0"`
	IdleTimeout       time.Duration `env:"CLIENT_HTTP_IDLE_TIMEOUT" env-required:"true" validate:"gt=0"`
	MaxHeaderBytes    int           `env:"CLIENT_HTTP_MAX_HEADER_BYTES" env-required:"true" validate:"gt=0"`
}

type DatabaseConfig struct {
	URL               string        `env:"CLIENT_DATABASE_URL" env-required:"true" validate:"required,url"`
	ConnectTimeout    time.Duration `env:"CLIENT_DB_CONNECT_TIMEOUT" env-required:"true" validate:"gt=0"`
	MaxConnections    int32         `env:"CLIENT_DB_MAX_CONNS" env-required:"true" validate:"gt=0"`
	MinConnections    int32         `env:"CLIENT_DB_MIN_CONNS" env-required:"true" validate:"gte=0,ltefield=MaxConnections"`
	MaxConnLifetime   time.Duration `env:"CLIENT_DB_MAX_CONN_LIFETIME" env-required:"true" validate:"gt=0"`
	MaxConnIdleTime   time.Duration `env:"CLIENT_DB_MAX_CONN_IDLE_TIME" env-required:"true" validate:"gt=0"`
	HealthCheckPeriod time.Duration `env:"CLIENT_DB_HEALTH_CHECK_PERIOD" env-required:"true" validate:"gt=0"`
}

func Load() (Config, error) {
	var cfg Config
	if err := cleanenv.ReadEnv(&cfg); err != nil {
		return Config{}, fmt.Errorf("read environment: %w", err)
	}

	validate := validator.New(validator.WithRequiredStructEnabled())
	if err := validate.Struct(cfg); err != nil {
		return Config{}, fmt.Errorf("validate config: %w", err)
	}
	_, port, err := net.SplitHostPort(cfg.HTTP.Address)
	if err != nil {
		return Config{}, fmt.Errorf("CLIENT_HTTP_ADDR must have host:port form with a valid port")
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || validate.Var(portNumber, "required,port") != nil {
		return Config{}, fmt.Errorf("CLIENT_HTTP_ADDR must have host:port form with a valid port")
	}
	parsed, err := url.Parse(cfg.Database.URL)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Hostname() == "" || parsed.Path == "" || parsed.Path == "/" {
		return Config{}, fmt.Errorf("CLIENT_DATABASE_URL must be a postgres URL with host and database name")
	}
	if strings.TrimSpace(cfg.KafkaConsumerGroup) == "" {
		return Config{}, fmt.Errorf("CLIENT_KAFKA_CONSUMER_GROUP is required")
	}
	for _, broker := range strings.Split(cfg.KafkaBrokers, ",") {
		if strings.TrimSpace(broker) == "" {
			return Config{}, fmt.Errorf("CLIENT_KAFKA_BROKERS must be a comma-separated list of addresses")
		}
		_, port, err := net.SplitHostPort(strings.TrimSpace(broker))
		if err != nil {
			return Config{}, fmt.Errorf("CLIENT_KAFKA_BROKERS must contain host:port addresses: %w", err)
		}
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber < 1 || portNumber > 65535 {
			return Config{}, fmt.Errorf("CLIENT_KAFKA_BROKERS must contain valid ports")
		}
	}
	return cfg, nil
}
