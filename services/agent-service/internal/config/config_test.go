package config

import "testing"

func TestLoad(t *testing.T) {
	t.Setenv("AGENT_DATABASE_URL", "postgres://agent_user:fixture@127.0.0.1:5432/agent_db?sslmode=disable")
	cfg, err := Load()

	if err != nil || cfg.KafkaConsumerGroup != "agent-service" || cfg.HTTP.Address != ":8084" {
		t.Fatalf("config=%+v err=%v", cfg, err)
	}
	for _, tc := range []struct{ key, value string }{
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
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			t.Setenv(tc.key, tc.value)

			if _, err := Load(); err == nil {
				t.Fatal("accepted invalid configuration")
			}
		})
	}
}
