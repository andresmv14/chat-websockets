// Package server expone la API HTTP y el endpoint de upgrade a WebSocket.

package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"chat-ws/internal/auth"
	"chat-ws/internal/hub"
	"chat-ws/internal/room"
	"chat-ws/internal/ws"
)

// Store es lo que los handlers HTTP necesitan de la persistencia.
type Store interface {
	CreateRoom(ctx context.Context, r room.Room) (room.Room, error)
	ListRooms(ctx context.Context) ([]room.Room, error)
	RoomByID(ctx context.Context, id string) (room.Room, error)
	RoomHistory(ctx context.Context, roomID, before string, limit int) (room.Page, error)
	DirectHistory(ctx context.Context, userA, userB int64, before string, limit int) (room.Page, error)
}

// Server agrupa las dependencias de la capa HTTP.
type Server struct {
	cfg      Config
	store    Store
	hub      *hub.Hub
	tokens   *auth.Manager
	upgrader *websocket.Upgrader
	logger   *slog.Logger
}

// New construye el servidor con sus dependencias ya resueltas.
func New(cfg Config, st Store, h *hub.Hub, tokens *auth.Manager, logger *slog.Logger) *Server {
	return &Server{
		cfg:      cfg,
		store:    st,
		hub:      h,
		tokens:   tokens,
		upgrader: ws.NewUpgrader(cfg.AllowedOrigins),
		logger:   logger,
	}
}

// Handler devuelve el router con los middlewares ya aplicados.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.Handle("GET /ws", chain(http.HandlerFunc(s.handleWS),
		authenticate(s.tokens, true)))

	authenticated := func(h http.HandlerFunc) http.Handler {
		return chain(h, authenticate(s.tokens, false))
	}
	mux.Handle("GET /rooms", authenticated(s.handleListRooms))
	mux.Handle("POST /rooms", authenticated(s.handleCreateRoom))
	mux.Handle("GET /rooms/{id}/messages", authenticated(s.handleRoomMessages))
	mux.Handle("GET /direct/{id}/messages", authenticated(s.handleDirectMessages))

	mux.HandleFunc("GET /healthz", s.handleHealth)

	return chain(mux, recoverPanic(s.logger), logRequests(s.logger))
}

// HTTPServer arma el http.Server. No se fijan ReadTimeout ni WriteTimeout

func (s *Server) HTTPServer() *http.Server {
	return &http.Server{
		Addr:              ":" + s.cfg.Port,
		Handler:           s.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
}
