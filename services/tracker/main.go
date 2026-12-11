package main

import (
	"context"
	"log/slog"
	"os"

	"tracker/store"
)

func main() {
	ctx := context.Background()
	cfg := LoadConfig()

	if err := store.Migrate(ctx, cfg.DatabaseURL); err != nil {
		slog.Error("migration failed", "error", err)
		os.Exit(1)
	}
	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		slog.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer pool.Close()

	slog.Info("tracker database ready")
}
