package main

import "os"

// Config holds everything read from environment variables.
type Config struct {
	TriageBotID   string // the agent allowed to write internal comments
	DatabaseURL   string
	IdentityAddr  string
	RabbitURL     string
	GRPCPort      string
	KeysFile      string
	GatewaySecret string // proves a webhook call comes from the Gateway; empty refuses all of them
}

func LoadConfig() Config {
	return Config{
		TriageBotID:   env("TRIAGE_BOT_ID", ""),
		DatabaseURL:   env("DB_URL", "postgres://forge:forge@localhost:5442/tracker"),
		IdentityAddr:  env("IDENTITY_ADDR", "localhost:9001"),
		RabbitURL:     env("RABBIT_URL", "amqp://forge:forge@localhost:5672/"),
		GRPCPort:      env("GRPC_PORT", "9002"),
		KeysFile:      env("KEYS_FILE", "keys-cache.json"),
		GatewaySecret: env("GATEWAY_SECRET", ""),
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
