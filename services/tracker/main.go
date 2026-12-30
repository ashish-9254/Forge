package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"google.golang.org/grpc"

	"tracker/auth"
	"tracker/events"
	trackerpb "tracker/gen/go/tracker"
	"tracker/members"
	"tracker/server"
	"tracker/store"
)

func main() {
	if err := run(); err != nil {
		slog.Error("tracker failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	cfg := LoadConfig()

	if err := store.Migrate(ctx, cfg.DatabaseURL); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	pool, err := store.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	db := store.NewDB(pool)

	identity, err := members.NewIdentityClient(cfg.IdentityAddr, 3*time.Second)
	if err != nil {
		return err
	}
	defer identity.Close()

	keys := auth.NewKeys(identity, cfg.KeysFile)
	keys.Load(ctx)

	lis, err := net.Listen("tcp", ":"+cfg.GRPCPort)
	if err != nil {
		return fmt.Errorf("listen on port %s: %w", cfg.GRPCPort, err)
	}
	grpcServer := grpc.NewServer(grpc.UnaryInterceptor(auth.UnaryInterceptor(auth.NewVerifier(keys), cfg.GatewaySecret)))
	resolver := members.NewResolver(db.Store(), identity)
	srv := server.New(db, resolver, identity)
	srv.SetTriageBot(cfg.TriageBotID)
	trackerpb.RegisterTrackerServiceServer(grpcServer, srv)

	consumer := events.NewConsumer(cfg.RabbitURL, "tracker.q", events.MemberKeys, events.NewMemberHandler(db))
	publisher := events.NewPublisher(cfg.RabbitURL, db.Store())

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		consumer.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		publisher.Run(ctx)
	}()

	serveErr := make(chan error, 1)
	go func() { serveErr <- grpcServer.Serve(lis) }()
	slog.Info("tracker started", "grpc", lis.Addr().String())

	select {
	case <-ctx.Done():
	case err := <-serveErr:
		stop()
		wg.Wait()
		return fmt.Errorf("grpc server: %w", err)
	}
	grpcServer.GracefulStop()
	wg.Wait()
	slog.Info("tracker stopped")
	return nil
}
