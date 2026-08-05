package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"chat-ws/internal/room"
	"chat-ws/internal/store"
	"chat-ws/internal/ws"
)

// handleWS sube la conexión a WebSocket y la entrega al hub. A partir del
// upgrade el handler no vuelve hasta que el cliente se va: se queda dentro de
// ReadPump, que es lo que mantiene vivo el contexto de la petición y con él el
// plazo de las consultas del cliente.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	identity, ok := IdentityFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_token", "se requiere autenticación")
		return
	}

	conn, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.logger.Warn("upgrade rechazado", "usuario", identity.ID, "error", err)
		return
	}

	wsConn := ws.NewConn(conn, s.cfg.SendBuffer, s.logger)

	client, err := s.hub.Attach(r.Context(), identity, wsConn)
	if err != nil {
		s.logger.Warn("no se pudo registrar la conexión", "usuario", identity.ID, "error", err)
		wsConn.Close()

		wsConn.WritePump()
		return
	}
	defer s.hub.Detach(client)

	go wsConn.WritePump()
	wsConn.ReadPump(client.Handle)
}

// handleHealth responde el estado del hub. Sirve al balanceador para sacar de
// rotación una instancia cuyo hub ya no responde.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	stats, err := s.hub.Stats(ctx)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "shutting_down", "el servidor se está apagando")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":   "ok",
		"instance": s.hub.InstanceID(),
		"hub":      stats,
	})
}

func (s *Server) handleListRooms(w http.ResponseWriter, r *http.Request) {
	rooms, err := s.store.ListRooms(r.Context())
	if err != nil {
		s.logger.Error("listando salas", "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "no se pudieron listar las salas")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"rooms": rooms})
}

func (s *Server) handleCreateRoom(w http.ResponseWriter, r *http.Request) {
	identity, _ := IdentityFrom(r.Context())

	var req struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}

	newRoom, err := room.New(req.Name, identity.ID, time.Now())
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_room", err.Error())
		return
	}

	created, err := s.store.CreateRoom(r.Context(), newRoom)
	if errors.Is(err, store.ErrRoomExists) {
		writeError(w, http.StatusConflict, "room_exists", "ya existe una sala con ese identificador")
		return
	}
	if err != nil {
		s.logger.Error("creando sala", "sala", newRoom.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "no se pudo crear la sala")
		return
	}

	w.Header().Set("Location", "/rooms/"+created.ID+"/messages")
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleRoomMessages(w http.ResponseWriter, r *http.Request) {
	roomID := r.PathValue("id")
	if !room.ValidID(roomID) {
		writeError(w, http.StatusBadRequest, "invalid_room", "identificador de sala inválido")
		return
	}

	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}

	if _, err := s.store.RoomByID(r.Context(), roomID); errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "room_not_found", "la sala no existe")
		return
	} else if err != nil {
		s.logger.Error("consultando sala", "sala", roomID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "no se pudo consultar la sala")
		return
	}

	page, err := s.store.RoomHistory(r.Context(), roomID, r.URL.Query().Get("before"), limit)
	if errors.Is(err, store.ErrInvalidCursor) {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "el parámetro before debe ser un id de mensaje")
		return
	}
	if err != nil {
		s.logger.Error("leyendo historial", "sala", roomID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "no se pudo leer el historial")
		return
	}

	writeJSON(w, http.StatusOK, page)
}

// handleDirectMessages devuelve la conversación privada con otro usuario. Solo
// se puede pedir la propia: el id del path es el interlocutor, nunca el dueño
// de la conversación.
func (s *Server) handleDirectMessages(w http.ResponseWriter, r *http.Request) {
	identity, _ := IdentityFrom(r.Context())

	other, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || other <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_user", "identificador de usuario inválido")
		return
	}

	limit, ok := parseLimit(w, r)
	if !ok {
		return
	}

	page, err := s.store.DirectHistory(r.Context(), identity.ID, other, r.URL.Query().Get("before"), limit)
	if errors.Is(err, store.ErrInvalidCursor) {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "el parámetro before debe ser un id de mensaje")
		return
	}
	if err != nil {
		s.logger.Error("leyendo mensajes directos", "usuario", identity.ID, "error", err)
		writeError(w, http.StatusInternalServerError, "internal_error", "no se pudieron leer los mensajes")
		return
	}

	writeJSON(w, http.StatusOK, page)
}

// parseLimit lee ?limit= con el mismo tope que el historial del WebSocket.
func parseLimit(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := r.URL.Query().Get("limit")
	if raw == "" {
		return room.HistoryLimit, true
	}

	limit, err := strconv.Atoi(raw)
	if err != nil || limit < 1 || limit > room.MaxHistoryLimit {
		writeError(w, http.StatusBadRequest, "invalid_limit",
			"limit debe ser un entero entre 1 y "+strconv.Itoa(room.MaxHistoryLimit))
		return 0, false
	}
	return limit, true
}
