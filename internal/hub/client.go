package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"chat-ws/internal/auth"
	"chat-ws/internal/room"
	"chat-ws/internal/store"
	"chat-ws/internal/ws"
)

type commandKind int

const (
	cmdJoin commandKind = iota
	cmdLeave
	cmdRoom
	cmdDirect
	cmdSelf
)

type command struct {
	kind     commandKind
	client   *Client
	room     string
	payload  []byte
	skipUser int64
	toUser   int64
	fromUser int64
}

type busEvent struct {
	Instance string          `json:"instance"`
	Room     string          `json:"room,omitempty"`
	ToUser   int64           `json:"to_user,omitempty"`
	FromUser int64           `json:"from_user,omitempty"`
	SkipUser int64           `json:"skip_user,omitempty"`
	Payload  json.RawMessage `json:"payload"`
}

// Client es una conexión registrada en el hub.

type Client struct {
	hub  *Hub
	user auth.Identity
	conn Sender

	ctx    context.Context
	joined map[string]struct{}
}

// Handle procesa un frame del cliente. Lo invoca ws.Conn.ReadPump, es decir, se

func (c *Client) Handle(in ws.Inbound) {
	switch in.Type {
	case ws.TypeJoin:
		c.handleJoin(in.Room)
	case ws.TypeLeave:
		c.handleLeave(in.Room)
	case ws.TypeMessage:
		c.handleMessage(in.Room, in.Body)
	case ws.TypeTyping:
		c.handleTyping(in.Room, in.Typing == nil || *in.Typing)
	case ws.TypeDirect:
		c.handleDirect(in.To, in.Body)
	}
}

func (c *Client) handleJoin(roomID string) {
	if _, already := c.joined[roomID]; already {
		return
	}

	ctx, cancel := c.storeCtx()
	_, err := c.hub.store.RoomByID(ctx, roomID)
	cancel()
	if errors.Is(err, store.ErrNotFound) {
		c.sendError(ws.CodeRoomNotFound, fmt.Sprintf("la sala %q no existe, créala con POST /rooms", roomID))
		return
	}
	if err != nil {
		c.hub.logger.Error("consultando sala", "sala", roomID, "error", err)
		c.sendError(ws.CodeInternal, "no se pudo comprobar la sala")
		return
	}

	c.joined[roomID] = struct{}{}

	ev := ws.Event{Type: ws.TypeJoin, Room: roomID, From: &c.user, SentAt: time.Now().UTC()}
	payload, ok := c.hub.encode(ev)
	if !ok {
		return
	}
	if !c.hub.send(command{kind: cmdJoin, client: c, room: roomID, payload: payload}) {
		return
	}
	c.hub.publish(busEvent{Room: roomID, Payload: payload})

	c.sendHistory(roomID)
}

func (c *Client) sendHistory(roomID string) {
	ctx, cancel := c.storeCtx()
	page, err := c.hub.store.RoomHistory(ctx, roomID, "", room.HistoryLimit)
	cancel()
	if err != nil {
		c.hub.logger.Error("leyendo historial", "sala", roomID, "error", err)
		c.sendError(ws.CodeInternal, "no se pudo cargar el historial")
		return
	}

	payload, ok := c.hub.encode(ws.Event{
		Type:       ws.TypeHistory,
		Room:       roomID,
		Messages:   page.Messages,
		NextBefore: page.NextBefore,
	})
	if ok {
		c.hub.send(command{kind: cmdSelf, client: c, payload: payload})
	}
}

func (c *Client) handleLeave(roomID string) {
	if _, ok := c.joined[roomID]; !ok {
		c.sendError(ws.CodeNotInRoom, fmt.Sprintf("no estás en la sala %q", roomID))
		return
	}
	delete(c.joined, roomID)

	ev := ws.Event{Type: ws.TypeLeave, Room: roomID, From: &c.user, SentAt: time.Now().UTC()}
	payload, ok := c.hub.encode(ev)
	if !ok {
		return
	}
	if !c.hub.send(command{kind: cmdLeave, client: c, room: roomID, payload: payload}) {
		return
	}
	c.hub.publish(busEvent{Room: roomID, Payload: payload})
}

func (c *Client) handleMessage(roomID, body string) {
	if _, ok := c.joined[roomID]; !ok {
		c.sendError(ws.CodeNotInRoom, fmt.Sprintf("únete a %q antes de escribir", roomID))
		return
	}

	clean, err := room.CleanBody(body)
	if err != nil {
		c.sendError(ws.CodeInvalidBody, err.Error())
		return
	}

	ctx, cancel := c.storeCtx()
	saved, err := c.hub.store.SaveMessage(ctx, room.Message{
		RoomID:   roomID,
		SenderID: c.user.ID,
		Sender:   c.user.Username,
		Body:     clean,
		SentAt:   time.Now().UTC(),
	})
	cancel()
	if err != nil {
		c.hub.logger.Error("guardando mensaje", "sala", roomID, "error", err)
		c.sendError(ws.CodeInternal, "no se pudo guardar el mensaje")
		return
	}

	payload, ok := c.hub.encode(ws.Event{
		Type:   ws.TypeMessage,
		Room:   roomID,
		ID:     saved.ID,
		From:   &c.user,
		Body:   saved.Body,
		SentAt: saved.SentAt,
	})
	if !ok {
		return
	}

	if !c.hub.send(command{kind: cmdRoom, client: c, room: roomID, payload: payload}) {
		return
	}
	c.hub.publish(busEvent{Room: roomID, Payload: payload})
}

func (c *Client) handleTyping(roomID string, typing bool) {
	if _, ok := c.joined[roomID]; !ok {
		c.sendError(ws.CodeNotInRoom, fmt.Sprintf("no estás en la sala %q", roomID))
		return
	}

	payload, ok := c.hub.encode(ws.Event{
		Type:   ws.TypeTyping,
		Room:   roomID,
		From:   &c.user,
		Typing: ws.Flag(typing),
	})
	if !ok {
		return
	}

	if !c.hub.send(command{kind: cmdRoom, client: c, room: roomID, payload: payload, skipUser: c.user.ID}) {
		return
	}
	c.hub.publish(busEvent{Room: roomID, SkipUser: c.user.ID, Payload: payload})
}

func (c *Client) handleDirect(to int64, body string) {
	clean, err := room.CleanBody(body)
	if err != nil {
		c.sendError(ws.CodeInvalidBody, err.Error())
		return
	}

	ctx, cancel := c.storeCtx()
	saved, err := c.hub.store.SaveMessage(ctx, room.Message{
		RecipientID: to,
		SenderID:    c.user.ID,
		Sender:      c.user.Username,
		Body:        clean,
		SentAt:      time.Now().UTC(),
	})
	cancel()
	if err != nil {
		c.hub.logger.Error("guardando mensaje directo", "destinatario", to, "error", err)
		c.sendError(ws.CodeInternal, "no se pudo guardar el mensaje")
		return
	}

	payload, ok := c.hub.encode(ws.Event{
		Type:   ws.TypeDirect,
		ID:     saved.ID,
		From:   &c.user,
		To:     &auth.Identity{ID: to},
		Body:   saved.Body,
		SentAt: saved.SentAt,
	})
	if !ok {
		return
	}

	if !c.hub.send(command{kind: cmdDirect, client: c, toUser: to, fromUser: c.user.ID, payload: payload}) {
		return
	}
	c.hub.publish(busEvent{ToUser: to, FromUser: c.user.ID, Payload: payload})
}

func (c *Client) storeCtx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(c.ctx, c.hub.cfg.StoreTimeout)
}

func (c *Client) send(payload []byte) {
	err := c.conn.Send(payload)
	if err == nil {
		return
	}
	if errors.Is(err, ws.ErrBufferFull) {
		c.hub.logger.Warn("cliente lento, cerrando", "usuario", c.user.ID, "remote", c.conn.RemoteAddr())
	}
	c.conn.Close()
}

func (c *Client) sendError(code, message string) {
	payload, ok := c.hub.encode(ws.ErrorEvent(code, message))
	if ok {
		c.send(payload)
	}
}
