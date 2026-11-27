package config

import (
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Setenv("AGENT_CAPACITY", "5")
	t.Setenv("AGENT_OFFER_TTL", "5m")
	t.Setenv("AGENT_DISPATCH_RETRY_DELAY", "5s")
	t.Setenv("AGENT_DISPATCH_POLL_INTERVAL", "1s")
	t.Setenv("AGENT_DISPATCH_OPERATION_TIMEOUT", "5s")
	t.Setenv("AGENT_ACTIVATION_POLL_INTERVAL", "1s")
	t.Setenv("AGENT_ACTIVATION_OPERATION_TIMEOUT", "10s")
	t.Setenv("AGENT_ACTIVATION_LEASE_DURATION", "30s")
	t.Setenv("AGENT_ACTIVATION_RETRY_DELAY", "2s")
	t.Setenv("AGENT_EXPIRATION_POLL_INTERVAL", "1s")
	t.Setenv("AGENT_EXPIRATION_OPERATION_TIMEOUT", "5s")
	t.Setenv("AGENT_OUTBOX_POLL_INTERVAL", "500ms")
	t.Setenv("AGENT_OUTBOX_OPERATION_TIMEOUT", "15s")
	t.Setenv("AGENT_OUTBOX_FINISH_TIMEOUT", "5s")
	t.Setenv("AGENT_OUTBOX_LEASE_DURATION", "30s")
	t.Setenv("AGENT_OUTBOX_RETRY_DELAY", "2s")
	t.Setenv("AGENT_DATABASE_URL", "postgres://agent_user:fixture@127.0.0.1:5432/agent_db?sslmode=disable")
	cfg, err := Load()

	if err != nil || cfg.KafkaConsumerGroup != "agent-service" || cfg.HTTP.Address != ":8084" {
		t.Fatalf("config=%+v err=%v", cfg, err)
	}
	if cfg.JWT.JWKSURL != "http://127.0.0.1:8082/.well-known/jwks.json" || cfg.JWT.Issuer != "smart-credit-auth" ||
		cfg.JWT.Audience != "smart-credit" || cfg.JWT.Timeout != 2*time.Second || cfg.JWT.CacheTTL != 5*time.Minute {
		t.Fatalf("JWT=%+v", cfg.JWT)
	}
	if cfg.ClientAccess.Issuer != "agent-service" {
		t.Fatalf("service JWT issuer=%q", cfg.ClientAccess.Issuer)
	}
	if cfg.Dispatch.ReassignmentCooldown != 3*time.Minute || cfg.Dispatch.Capacity != 5 || cfg.Dispatch.OfferTTL != 5*time.Minute || cfg.Dispatch.RetryDelay != 5*time.Second ||
		cfg.Dispatch.PollInterval != time.Second || cfg.Dispatch.OperationTimeout != 5*time.Second {
		t.Fatalf("Dispatch=%+v", cfg.Dispatch)
	}
	if cfg.Expiration.PollInterval != time.Second || cfg.Expiration.OperationTimeout != 5*time.Second {
		t.Fatalf("Expiration=%+v", cfg.Expiration)
	}
	if cfg.Outbox.PollInterval != 500*time.Millisecond || cfg.Outbox.OperationTimeout != 15*time.Second ||
		cfg.Outbox.FinishTimeout != 5*time.Second || cfg.Outbox.LeaseDuration != 30*time.Second || cfg.Outbox.RetryDelay != 2*time.Second {
		t.Fatalf("Outbox=%+v", cfg.Outbox)
	}
	if cfg.Activation.PollInterval != time.Second || cfg.Activation.OperationTimeout != 10*time.Second ||
		cfg.Activation.LeaseDuration != 30*time.Second || cfg.Activation.RetryDelay != 2*time.Second {
		t.Fatalf("Activation=%+v", cfg.Activation)
	}
	for _, tc := range []struct{ key, value string }{
		{"AGENT_ACTIVATION_POLL_INTERVAL", "0s"},
		{"AGENT_ACTIVATION_OPERATION_TIMEOUT", "0s"},
		{"AGENT_ACTIVATION_LEASE_DURATION", "10s"},
		{"AGENT_ACTIVATION_LEASE_DURATION", "11s"},
		{"AGENT_ACTIVATION_RETRY_DELAY", "1ns"},
		{"AGENT_DATABASE_URL", "http://localhost/agent_db"},
		{"AGENT_DATABASE_URL", "postgres://localhost/"},
		{"AGENT_KAFKA_BROKERS", "localhost:0"},
		{"AGENT_KAFKA_BROKERS", "localhost:9092,"},
		{"AGENT_KAFKA_CONSUMER_GROUP", " "},
		{"AGENT_HTTP_ADDR", "localhost:65536"},
		{"AGENT_DB_MAX_CONNS", "0"},
		{"AGENT_DB_MIN_CONNS", "11"},
		{"AGENT_READINESS_TIMEOUT", "15s"},
		{"AGENT_SHUTDOWN_TIMEOUT", "0s"},
		{"AGENT_JWKS_URL", "invalid"},
		{"AGENT_JWKS_URL", "file:///tmp/keys"},
		{"AGENT_JWT_ISSUER", ""},
		{"AGENT_JWT_AUDIENCE", ""},
		{"AGENT_JWKS_TIMEOUT", "0s"},
		{"AGENT_JWKS_CACHE_TTL", "-1s"},
		{"AGENT_CLIENT_SERVICE_URL", "http://user:pass@localhost:8083"},
		{"AGENT_CLIENT_SERVICE_URL", "http://localhost:8083/path"},
		{"AGENT_CLIENT_SERVICE_URL", "http://localhost:8083?query=1"},
		{"AGENT_CLIENT_ACCESS_TIMEOUT", "0s"},
		{"AGENT_CLIENT_ACCESS_TIMEOUT", "6s"},
		{"AGENT_ASSIGNMENT_READ_TIMEOUT", "10s"},
		{"AGENT_SERVICE_JWT_PRIVATE_KEY_PATH", "key.pem"},
		{"AGENT_SERVICE_JWT_KEY_ID", "kid-without-key"},
		{"AGENT_REASSIGNMENT_COOLDOWN", "0s"},
		{"AGENT_REASSIGNMENT_COOLDOWN", "-1s"},
		{"AGENT_REASSIGNMENT_COOLDOWN", "1ns"},
		{"AGENT_CAPACITY", "0"},
		{"AGENT_OFFER_TTL", "0s"},
		{"AGENT_OFFER_TTL", "1ns"},
		{"AGENT_DISPATCH_RETRY_DELAY", "-1s"},
		{"AGENT_DISPATCH_RETRY_DELAY", "1ns"},
		{"AGENT_DISPATCH_POLL_INTERVAL", "0s"},
		{"AGENT_DISPATCH_OPERATION_TIMEOUT", "0s"},
		{"AGENT_EXPIRATION_POLL_INTERVAL", "0s"},
		{"AGENT_EXPIRATION_POLL_INTERVAL", "-1s"},
		{"AGENT_EXPIRATION_OPERATION_TIMEOUT", "0s"},
		{"AGENT_OUTBOX_POLL_INTERVAL", "0s"},
		{"AGENT_OUTBOX_OPERATION_TIMEOUT", "0s"},
		{"AGENT_OUTBOX_OPERATION_TIMEOUT", "1ns"},
		{"AGENT_OUTBOX_FINISH_TIMEOUT", "0s"},
		{"AGENT_OUTBOX_FINISH_TIMEOUT", "10s"},
		{"AGENT_OUTBOX_LEASE_DURATION", "21s"},
		{"AGENT_OUTBOX_LEASE_DURATION", "-1s"},
		{"AGENT_OUTBOX_RETRY_DELAY", "0s"},
		{"AGENT_OUTBOX_RETRY_DELAY", "1ns"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)

			if _, err := Load(); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}

func TestLoadJWT(t *testing.T) {
	t.Setenv("AGENT_DATABASE_URL", "postgres://localhost/agent_test_db")
	t.Setenv("AGENT_JWKS_URL", "http://auth:8082/.well-known/jwks.json")
	t.Setenv("AGENT_JWT_ISSUER", "custom-auth")
	t.Setenv("AGENT_JWT_AUDIENCE", "custom-audience")
	t.Setenv("AGENT_JWKS_TIMEOUT", "1s")
	t.Setenv("AGENT_JWKS_CACHE_TTL", "2m")
	cfg, err := Load()
	if err != nil || cfg.JWT.JWKSURL != "http://auth:8082/.well-known/jwks.json" || cfg.JWT.Issuer != "custom-auth" ||
		cfg.JWT.Audience != "custom-audience" || cfg.JWT.Timeout != time.Second || cfg.JWT.CacheTTL != 2*time.Minute {
		t.Fatalf("JWT=%+v err=%v", cfg.JWT, err)
	}
}

func TestLoadReassignmentCooldown(t *testing.T) {
	t.Setenv("AGENT_DATABASE_URL", "postgres://localhost/agent_test_db")
	t.Setenv("AGENT_REASSIGNMENT_COOLDOWN", "7m")
	cfg, err := Load()
	if err != nil || cfg.Dispatch.ReassignmentCooldown != 7*time.Minute {
		t.Fatalf("cooldown=%v err=%v", cfg.Dispatch.ReassignmentCooldown, err)
	}
}
