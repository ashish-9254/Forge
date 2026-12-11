package main

import "os"

// Config holds everything read from environment variables.
type Config struct {
	DatabaseURL string
}

func LoadConfig() Config {
	return Config{
		DatabaseURL: env("DB_URL", "postgres://forge:forge@localhost:5442/tracker"),
	}
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
