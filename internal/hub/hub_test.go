package hub

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"chat-ws/internal/auth"
	"chat-ws/internal/room"
	"chat-ws/internal/store"
	"chat-ws/internal/ws"
)

type fakeConn struct {
	capacity int

	mu     sync.Mutex
	frames [][]byte
	closed bool

	queue []ws.Event
}

func newFakeConn(capacity int) *fakeConn {
	return &fakeConn{capacity: capacity}
}

func (f *fakeConn) Send(payload []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.closed {
		return ws.ErrConnClosed
	}
	if len(f.frames) >= f.capacity {
		return ws.ErrBufferFull
	}
	f.frames = append(f.frames, payload)
	return nil
}

func (f *fakeConn) Close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = true
}

func (f *fakeConn) RemoteAddr() string { return "fake" }

func (f *fakeConn) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

func (f *fakeConn) poll(t *testing.T) {
	t.Helper()

	f.mu.Lock()
	frames := f.frames
	f.frames = nil
	f.mu.Unlock()

	for _, raw := range frames {
		var ev ws.Event
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("frame ilegible: %v", err)
		}
		f.queue = append(f.queue, ev)
	}
}

func (f *fakeConn) pending(t *testing.T) []ws.Event {
	t.Helper()
	f.poll(t)
	return f.queue
}

func (f *fakeConn) clear(t *testing.T) {
	t.Helper()
	f.poll(t)
	f.queue = nil
}

func (f *fakeConn) waitFor(t *testing.T, typ ws.Type) ws.Event {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	for {
		f.poll(t)
		for i, ev := range f.queue {
			if ev.Type == typ {
				f.queue = append(f.queue[:i], f.queue[i+1:]...)
				return ev
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no llegó ningún evento %q; recibidos: %v", typ, types(f.queue))
		}
		time.Sleep(2 * time.Millisecond)
	}
}

func types(events []ws.Event) []ws.Type {
	out := make([]ws.Type, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.Type)
	}
	return out
}

type memStore struct {
	mu     sync.Mutex
	rooms  map[string]struct{}
	nextID int64
	msgs   map[string][]room.Message
}

func newMemStore(rooms ...string) *memStore {
	s := &memStore{rooms: make(map[string]struct{}), msgs: make(map[string][]room.Message)}
	for _, r := range rooms {
		s.rooms[r] = struct{}{}
	}
	return s
}

func (s *memStore) RoomByID(_ context.Context, id string) (room.Room, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.rooms[id]; !ok {
		return room.Room{}, store.ErrNotFound
	}
	return room.Room{ID: id, Name: id}, nil
}

func (s *memStore) SaveMessage(_ context.Context, m room.Message) (room.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.nextID++
	m.ID = s.nextID
	s.msgs[m.RoomID] = append(s.msgs[m.RoomID], m)
	return m, nil
}

func (s *memStore) RoomHistory(_ context.Context, roomID, _ string, limit int) (room.Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	all := s.msgs[roomID]
	if len(all) > limit {
		all = all[len(all)-limit:]
	}
	return room.Page{Messages: append([]room.Message(nil), all...)}, nil
}

func startHub(t *testing.T, st Store, buffer int) *Hub {
	t.Helper()

	h := New(Config{InstanceID: "test", SendBuffer: buffer}, st, nil,
		slog.New(slog.NewTextHandler(io.Discard, nil)))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Run(ctx)
	}()

	t.Cleanup(func() {
		cancel()
		<-done
	})

	return h
}

func attach(t *testing.T, h *Hub, id int64, name string, capacity int) (*Client, *fakeConn) {
	t.Helper()

	conn := newFakeConn(capacity)
	client, err := h.Attach(context.Background(), auth.Identity{ID: id, Username: name, Role: auth.RoleUser}, conn)
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	return client, conn
}

func stats(t *testing.T, h *Hub) Stats {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	s, err := h.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	return s
}

func waitStats(t *testing.T, h *Hub, want Stats) {
	t.Helper()

	deadline := time.Now().Add(2 * time.Second)
	var got Stats
	for time.Now().Before(deadline) {
		got = stats(t, h)
		if got == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("estado del hub = %+v, se esperaba %+v", got, want)
}

func TestJoinDifundeYEntregaHistorial(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore("general"), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)
	_, bloConn := attach(t, h, 2, "blo", 32)

	ana.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})

	if ev := anaConn.waitFor(t, ws.TypeJoin); ev.From == nil || ev.From.ID != 1 {
		t.Fatalf("el join no identifica al usuario: %+v", ev)
	}
	if ev := anaConn.waitFor(t, ws.TypePresence); len(ev.Users) != 1 {
		t.Fatalf("presencia = %+v, se esperaba un único usuario", ev.Users)
	}
	anaConn.waitFor(t, ws.TypeHistory)

	if got := bloConn.pending(t); len(got) != 0 {
		t.Fatalf("un cliente fuera de la sala recibió %v", types(got))
	}
}

func TestMensajeLlegaATodosLosDeLaSala(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore("general"), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)
	blo, bloConn := attach(t, h, 2, "blo", 32)

	ana.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	blo.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	anaConn.waitFor(t, ws.TypeHistory)
	bloConn.waitFor(t, ws.TypeHistory)

	ana.Handle(ws.Inbound{Type: ws.TypeMessage, Room: "general", Body: "hola"})

	for name, conn := range map[string]*fakeConn{"ana": anaConn, "blo": bloConn} {
		ev := conn.waitFor(t, ws.TypeMessage)
		if ev.Body != "hola" || ev.ID == 0 {
			t.Fatalf("%s recibió %+v, se esperaba el mensaje persistido", name, ev)
		}
	}
}

func TestTypingNoVuelveAlEmisor(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore("general"), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)
	blo, bloConn := attach(t, h, 2, "blo", 32)

	ana.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	blo.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	anaConn.waitFor(t, ws.TypeHistory)
	bloConn.waitFor(t, ws.TypeHistory)
	anaConn.clear(t)

	ana.Handle(ws.Inbound{Type: ws.TypeTyping, Room: "general", Typing: ws.Flag(true)})

	if ev := bloConn.waitFor(t, ws.TypeTyping); ev.Typing == nil || !*ev.Typing {
		t.Fatalf("blo recibió %+v, se esperaba typing=true", ev)
	}
	for _, ev := range anaConn.pending(t) {
		if ev.Type == ws.TypeTyping {
			t.Fatal("el emisor recibió su propio indicador de escritura")
		}
	}
}

func TestMensajeDirectoLlegaAAmbosExtremos(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore(), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)
	_, bloConn := attach(t, h, 2, "blo", 32)

	ana.Handle(ws.Inbound{Type: ws.TypeDirect, To: 2, Body: "en privado"})

	if ev := bloConn.waitFor(t, ws.TypeDirect); ev.Body != "en privado" {
		t.Fatalf("el destinatario recibió %+v", ev)
	}

	if ev := anaConn.waitFor(t, ws.TypeDirect); ev.To == nil || ev.To.ID != 2 {
		t.Fatalf("el emisor recibió %+v", ev)
	}
}

func TestDesconectarLimpiaPresencia(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore("general"), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)
	blo, bloConn := attach(t, h, 2, "blo", 32)

	ana.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	blo.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	anaConn.waitFor(t, ws.TypeHistory)
	bloConn.waitFor(t, ws.TypeHistory)

	h.Detach(blo)

	if ev := anaConn.waitFor(t, ws.TypeLeave); ev.From == nil || ev.From.ID != 2 {
		t.Fatalf("ana recibió %+v, se esperaba la salida de blo", ev)
	}
	waitStats(t, h, Stats{Clients: 1, Rooms: 1, Users: 1})

	h.Detach(ana)

	waitStats(t, h, Stats{})
}

func TestClienteLentoSeDesconectaEnLugarDeBloquearElHub(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore("general"), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)

	blo, bloConn := attach(t, h, 2, "blo", 2)

	ana.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	blo.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "general"})
	anaConn.waitFor(t, ws.TypeHistory)

	ana.Handle(ws.Inbound{Type: ws.TypeMessage, Room: "general", Body: "hola"})

	anaConn.waitFor(t, ws.TypeMessage)
	anaConn.waitFor(t, ws.TypeLeave)

	if !bloConn.isClosed() {
		t.Fatal("el cliente lento debería haberse cerrado")
	}
	waitStats(t, h, Stats{Clients: 1, Rooms: 1, Users: 1})
}

func TestJoinASalaInexistenteDevuelveError(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore(), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)

	ana.Handle(ws.Inbound{Type: ws.TypeJoin, Room: "fantasma"})

	if ev := anaConn.waitFor(t, ws.TypeError); ev.Code != ws.CodeRoomNotFound {
		t.Fatalf("código = %q, se esperaba %q", ev.Code, ws.CodeRoomNotFound)
	}
	waitStats(t, h, Stats{Clients: 1, Users: 1})
}

func TestEscribirSinUnirseDevuelveError(t *testing.T) {
	t.Parallel()

	h := startHub(t, newMemStore("general"), 32)
	ana, anaConn := attach(t, h, 1, "ana", 32)

	ana.Handle(ws.Inbound{Type: ws.TypeMessage, Room: "general", Body: "hola"})

	if ev := anaConn.waitFor(t, ws.TypeError); ev.Code != ws.CodeNotInRoom {
		t.Fatalf("código = %q, se esperaba %q", ev.Code, ws.CodeNotInRoom)
	}
}

// TestHubBajoConcurrencia existe para el detector de carreras: muchas

func TestHubBajoConcurrencia(t *testing.T) {
	t.Parallel()

	const clientes = 60
	rooms := []string{"uno", "dos", "tres"}
	h := startHub(t, newMemStore(rooms...), 256)

	var wg sync.WaitGroup
	for i := range clientes {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()

			identity := auth.Identity{ID: int64(i + 1), Username: "u", Role: auth.RoleUser}
			client, err := h.Attach(context.Background(), identity, newFakeConn(256))
			if err != nil {
				t.Errorf("Attach: %v", err)
				return
			}
			roomID := rooms[i%len(rooms)]

			client.Handle(ws.Inbound{Type: ws.TypeJoin, Room: roomID})
			for range 20 {
				client.Handle(ws.Inbound{Type: ws.TypeMessage, Room: roomID, Body: "hola"})
				client.Handle(ws.Inbound{Type: ws.TypeTyping, Room: roomID, Typing: ws.Flag(true)})
			}
			client.Handle(ws.Inbound{Type: ws.TypeLeave, Room: roomID})
			h.Detach(client)
		}(i)
	}
	wg.Wait()

	waitStats(t, h, Stats{})
}
