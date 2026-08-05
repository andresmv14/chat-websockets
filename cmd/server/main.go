// Command server arranca el servidor de chat: API HTTP, endpoint WebSocket,

package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"chat-ws/internal/auth"
	"chat-ws/internal/hub"
	"chat-ws/internal/server"
	"chat-ws/internal/store"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("el servidor terminó con error", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := server.Load()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := store.OpenSQLite(cfg.DatabaseDSN)
	if err != nil {
		return err
	}
	defer db.Close()

	bus, err := openBus(ctx, cfg, logger)
	if err != nil {
		return err
	}
	if closer, ok := bus.(*hub.RedisBus); ok {
		defer closer.Close()
	}

	h := hub.New(hub.Config{
		InstanceID: cfg.InstanceID,
		SendBuffer: cfg.SendBuffer,
	}, db, bus, logger)

	hubCtx, stopHub := context.WithCancel(context.Background())
	hubDone := make(chan struct{})
	go func() {
		defer close(hubDone)
		h.Run(hubCtx)
	}()

	srv := server.New(cfg, db, h, auth.NewManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.AccessTTL), logger).HTTPServer()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("servidor escuchando", "config", cfg, "instancia", h.InstanceID())
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		stopHub()
		<-hubDone
		return err
	case <-ctx.Done():
		logger.Info("apagando")
	}

	stopHub()
	<-hubDone

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return err
	}

	logger.Info("apagado completo")
	return nil
}

func openBus(ctx context.Context, cfg server.Config, logger *slog.Logger) (hub.Bus, error) {
	if cfg.RedisAddr == "" {
		logger.Info("sin REDIS_ADDR: modo instancia única, las salas no se comparten entre procesos")
		return nil, nil
	}

	connectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	bus, err := hub.NewRedisBus(connectCtx, cfg.RedisAddr, cfg.RedisPassword, cfg.RedisDB, cfg.RedisChannel)
	if err != nil {
		return nil, err
	}

	logger.Info("bus redis conectado", "addr", cfg.RedisAddr, "canal", cfg.RedisChannel)
	return bus, nil
}
