// Package hub enruta los mensajes entre conexiones.

package hub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"chat-ws/internal/auth"
	"chat-ws/internal/room"
	"chat-ws/internal/ws"
)

// ErrClosed indica que el hub ya no acepta conexiones porque se está apagando.
var ErrClosed = errors.New("hub cerrado")

// Sender es lo que el hub necesita de una conexión. Es una interfaz y no

type Sender interface {
	Send(payload []byte) error
	Close()
	RemoteAddr() string
}

// Store es la porción de la persistencia que usa el hub.
type Store interface {
	RoomByID(ctx context.Context, id string) (room.Room, error)
	SaveMessage(ctx context.Context, m room.Message) (room.Message, error)
	RoomHistory(ctx context.Context, roomID, before string, limit int) (room.Page, error)
}

// Bus propaga eventos entre instancias del servidor. Con una sola instancia se

type Bus interface {
	Publish(ctx context.Context, payload []byte) error
	Subscribe(ctx context.Context) (<-chan []byte, error)
	Close() error
}

// Config son los parámetros del hub.
type Config struct {
	InstanceID string

	SendBuffer int

	StoreTimeout time.Duration

	PublishBuffer int
}

// Stats es una foto del estado del hub.
type Stats struct {
	Clients int `json:"clients"`
	Rooms   int `json:"rooms"`
	Users   int `json:"users"`
}

// Hub es el enrutador central de conexiones.
type Hub struct {
	cfg    Config
	store  Store
	bus    Bus
	logger *slog.Logger

	register   chan *Client
	unregister chan *Client
	commands   chan command
	remote     chan busEvent
	stats      chan chan Stats
	outbound   chan []byte

	done chan struct{}

	clients map[*Client]struct{}
	rooms   map[string]map[*Client]struct{}
	users   map[int64]map[*Client]struct{}
}

// New crea un hub. Run debe lanzarse en su propia goroutine antes de aceptar

func New(cfg Config, st Store, bus Bus, logger *slog.Logger) *Hub {
	if cfg.SendBuffer <= 0 {
		cfg.SendBuffer = 64
	}
	if cfg.StoreTimeout <= 0 {
		cfg.StoreTimeout = 5 * time.Second
	}
	if cfg.PublishBuffer <= 0 {
		cfg.PublishBuffer = 1024
	}
	if cfg.InstanceID == "" {
		cfg.InstanceID = NewInstanceID()
	}
	if bus == nil {
		bus = nopBus{}
	}

	return &Hub{
		cfg:        cfg,
		store:      st,
		bus:        bus,
		logger:     logger,
		register:   make(chan *Client),
		unregister: make(chan *Client),
		commands:   make(chan command),
		remote:     make(chan busEvent, 256),
		stats:      make(chan chan Stats),
		outbound:   make(chan []byte, cfg.PublishBuffer),
		done:       make(chan struct{}),
		clients:    make(map[*Client]struct{}),
		rooms:      make(map[string]map[*Client]struct{}),
		users:      make(map[int64]map[*Client]struct{}),
	}
}

// InstanceID devuelve el identificador de esta instancia.
func (h *Hub) InstanceID() string { return h.cfg.InstanceID }

// NewInstanceID genera un identificador aleatorio para esta instancia. No se

func NewInstanceID() string {
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		return "instancia-" + time.Now().UTC().Format("150405.000000")
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// Run atiende el hub hasta que ctx se cancela. Al salir cierra todas las

func (h *Hub) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); h.runPublisher(ctx) }()
	go func() { defer wg.Done(); h.runSubscriber(ctx) }()

	defer func() {
		for c := range h.clients {
			c.conn.Close()
		}
		close(h.done)
		wg.Wait()
	}()

	for {
		select {
		case <-ctx.Done():
			h.logger.Info("hub apagándose", "clientes", len(h.clients))
			return

		case c := <-h.register:
			h.clients[c] = struct{}{}
			addTo(h.users, c.user.ID, c)

		case c := <-h.unregister:
			h.removeClient(c, "desconexión")

		case cmd := <-h.commands:
			h.apply(cmd)

		case ev := <-h.remote:
			h.applyRemote(ev)

		case reply := <-h.stats:
			reply <- Stats{Clients: len(h.clients), Rooms: len(h.rooms), Users: len(h.users)}
		}
	}
}

// Stats consulta al hub su estado. Va por channel porque los mapas son suyos:

func (h *Hub) Stats(ctx context.Context) (Stats, error) {
	reply := make(chan Stats, 1)
	select {
	case h.stats <- reply:
	case <-h.done:
		return Stats{}, ErrClosed
	case <-ctx.Done():
		return Stats{}, ctx.Err()
	}

	select {
	case s := <-reply:
		return s, nil
	case <-ctx.Done():
		return Stats{}, ctx.Err()
	}
}

// Attach registra una conexión ya autenticada y devuelve el cliente que

func (h *Hub) Attach(ctx context.Context, user auth.Identity, conn Sender) (*Client, error) {
	c := &Client{
		hub:    h,
		user:   user,
		conn:   conn,
		ctx:    ctx,
		joined: make(map[string]struct{}),
	}

	select {
	case h.register <- c:
		return c, nil
	case <-h.done:
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Detach desregistra al cliente y avisa de su salida a las salas donde estaba.

func (h *Hub) Detach(c *Client) {
	select {
	case h.unregister <- c:
	case <-h.done:
	}
}

func (h *Hub) apply(cmd command) {
	switch cmd.kind {
	case cmdJoin:
		if _, ok := h.clients[cmd.client]; !ok {
			return
		}
		addTo(h.rooms, cmd.room, cmd.client)
		h.deliverRoom(cmd.room, cmd.payload, 0)
		h.sendPresence(cmd.client, cmd.room)

	case cmdLeave:
		h.removeFromRoom(cmd.client, cmd.room)
		h.deliverRoom(cmd.room, cmd.payload, 0)

	case cmdRoom:
		h.deliverRoom(cmd.room, cmd.payload, cmd.skipUser)

	case cmdDirect:
		h.deliverUser(cmd.toUser, cmd.payload)

		if cmd.fromUser != cmd.toUser {
			h.deliverUser(cmd.fromUser, cmd.payload)
		}

	case cmdSelf:
		h.deliverClient(cmd.client, cmd.payload)
	}
}

func (h *Hub) applyRemote(ev busEvent) {
	if ev.Room != "" {
		h.deliverRoom(ev.Room, ev.Payload, ev.SkipUser)
		return
	}
	h.deliverUser(ev.ToUser, ev.Payload)
	if ev.FromUser != ev.ToUser {
		h.deliverUser(ev.FromUser, ev.Payload)
	}
}

func (h *Hub) deliverRoom(roomID string, payload []byte, skipUser int64) {
	h.deliver(h.rooms[roomID], payload, skipUser)
}

func (h *Hub) deliverUser(userID int64, payload []byte) {
	h.deliver(h.users[userID], payload, 0)
}

func (h *Hub) deliver(targets map[*Client]struct{}, payload []byte, skipUser int64) {
	if len(targets) == 0 {
		return
	}

	var lost []*Client
	for c := range targets {
		if skipUser != 0 && c.user.ID == skipUser {
			continue
		}
		if err := c.conn.Send(payload); err != nil {
			if errors.Is(err, ws.ErrBufferFull) {
				h.logger.Warn("cliente lento desconectado",
					"usuario", c.user.ID, "remote", c.conn.RemoteAddr())
			}
			lost = append(lost, c)
		}
	}

	for _, c := range lost {
		c.conn.Close()
		h.removeClient(c, "envío fallido")
	}
}

func (h *Hub) sendPresence(c *Client, roomID string) {
	members := h.rooms[roomID]
	users := make([]auth.Identity, 0, len(members))
	seen := make(map[int64]struct{}, len(members))
	for other := range members {
		if _, dup := seen[other.user.ID]; dup {
			continue
		}
		seen[other.user.ID] = struct{}{}
		users = append(users, other.user)
	}

	payload, ok := h.encode(ws.Event{Type: ws.TypePresence, Room: roomID, Users: users})
	if ok {
		h.deliverClient(c, payload)
	}
}

func (h *Hub) deliverClient(c *Client, payload []byte) {
	if err := c.conn.Send(payload); err != nil {
		if errors.Is(err, ws.ErrBufferFull) {
			h.logger.Warn("cliente lento desconectado",
				"usuario", c.user.ID, "remote", c.conn.RemoteAddr())
		}
		c.conn.Close()
		h.removeClient(c, "envío fallido")
	}
}

func (h *Hub) removeClient(c *Client, reason string) {
	if _, ok := h.clients[c]; !ok {
		return
	}
	delete(h.clients, c)
	removeFrom(h.users, c.user.ID, c)

	for roomID := range c.joined {
		h.removeFromRoom(c, roomID)

		ev := ws.Event{Type: ws.TypeLeave, Room: roomID, From: &c.user, SentAt: time.Now().UTC()}
		payload, ok := h.encode(ev)
		if !ok {
			continue
		}
		h.deliverRoom(roomID, payload, 0)

		h.publish(busEvent{Room: roomID, Payload: payload})
	}

	h.logger.Debug("cliente desregistrado", "usuario", c.user.ID, "motivo", reason)
}

func (h *Hub) removeFromRoom(c *Client, roomID string) {
	removeFrom(h.rooms, roomID, c)
}

func (h *Hub) publish(ev busEvent) {
	ev.Instance = h.cfg.InstanceID

	raw, err := json.Marshal(ev)
	if err != nil {
		h.logger.Error("codificando evento del bus", "error", err)
		return
	}

	select {
	case h.outbound <- raw:
	default:
		h.logger.Warn("cola del bus llena, evento descartado", "sala", ev.Room)
	}
}

func (h *Hub) runPublisher(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case raw := <-h.outbound:

			pubCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := h.bus.Publish(pubCtx, raw)
			cancel()
			if err != nil {
				h.logger.Error("publicando en el bus", "error", err)
			}
		}
	}
}

func (h *Hub) runSubscriber(ctx context.Context) {
	messages, err := h.bus.Subscribe(ctx)
	if err != nil {
		h.logger.Error("suscribiéndose al bus", "error", err)
		return
	}
	if messages == nil {
		return
	}

	for {
		select {
		case <-ctx.Done():
			return
		case raw, ok := <-messages:
			if !ok {
				return
			}

			var ev busEvent
			if err := json.Unmarshal(raw, &ev); err != nil {
				h.logger.Error("evento del bus ilegible", "error", err)
				continue
			}

			if ev.Instance == h.cfg.InstanceID {
				continue
			}

			select {
			case h.remote <- ev:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (h *Hub) send(cmd command) bool {
	select {
	case h.commands <- cmd:
		return true
	case <-h.done:
		return false
	}
}

func (h *Hub) encode(ev ws.Event) ([]byte, bool) {
	payload, err := ws.Encode(ev)
	if err != nil {
		h.logger.Error("codificando evento", "error", err)
		return nil, false
	}
	return payload, true
}

func addTo[K comparable](m map[K]map[*Client]struct{}, key K, c *Client) {
	set, ok := m[key]
	if !ok {
		set = make(map[*Client]struct{})
		m[key] = set
	}
	set[c] = struct{}{}
}

func removeFrom[K comparable](m map[K]map[*Client]struct{}, key K, c *Client) {
	set, ok := m[key]
	if !ok {
		return
	}
	delete(set, c)

	if len(set) == 0 {
		delete(m, key)
	}
}
