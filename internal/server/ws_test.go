package server

import (
	"context"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"chat-ws/internal/hub"
	"chat-ws/internal/room"
	"chat-ws/internal/ws"
)

func dial(t *testing.T, e *env, userID int64, name string) *websocket.Conn {
	t.Helper()

	target := e.wsURL + "?token=" + url.QueryEscape(e.token(t, userID, name))
	conn, resp, err := websocket.DefaultDialer.Dial(target, nil)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
			t.Fatalf("dial: %v (http %d)", err, resp.StatusCode)
		}
		t.Fatalf("dial: %v", err)
	}
	resp.Body.Close()
	t.Cleanup(func() { conn.Close() })

	return conn
}

func waitEvent(t *testing.T, conn *websocket.Conn, typ ws.Type) ws.Event {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}

	for {
		var ev ws.Event
		if err := conn.ReadJSON(&ev); err != nil {
			t.Fatalf("esperando %q: %v", typ, err)
		}
		if ev.Type == typ {
			return ev
		}
	}
}

func nextEvent(t *testing.T, conn *websocket.Conn) ws.Event {
	t.Helper()

	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}

	var ev ws.Event
	if err := conn.ReadJSON(&ev); err != nil {
		t.Fatalf("leyendo frame: %v", err)
	}
	return ev
}

func send(t *testing.T, conn *websocket.Conn, in ws.Inbound) {
	t.Helper()

	if err := conn.WriteJSON(in); err != nil {
		t.Fatalf("enviando %s: %v", in.Type, err)
	}
}

func createRoom(t *testing.T, e *env, name string) string {
	t.Helper()

	r, err := room.New(name, 1, time.Now())
	if err != nil {
		t.Fatalf("room.New: %v", err)
	}
	created, err := e.store.CreateRoom(context.Background(), r)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	return created.ID
}

func waitClients(t *testing.T, h *hub.Hub, want int) {
	t.Helper()

	deadline := time.Now().Add(5 * time.Second)
	for {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		stats, err := h.Stats(ctx)
		cancel()
		if err != nil {
			t.Fatalf("Stats: %v", err)
		}
		if stats.Clients == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("clientes = %d, se esperaban %d", stats.Clients, want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDosClientesChateanEnLaMismaSala(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	sala := createRoom(t, e, "general")

	ana := dial(t, e, 1, "ana")
	blo := dial(t, e, 2, "blo")

	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)

	send(t, blo, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, blo, ws.TypeHistory)

	if ev := waitEvent(t, ana, ws.TypeJoin); ev.From == nil || ev.From.ID != 2 {
		t.Fatalf("ana debería ver el join de blo, recibió %+v", ev)
	}

	send(t, blo, ws.Inbound{Type: ws.TypeMessage, Room: sala, Body: "hola a todos"})

	for nombre, conn := range map[string]*websocket.Conn{"ana": ana, "blo": blo} {
		ev := waitEvent(t, conn, ws.TypeMessage)
		if ev.Body != "hola a todos" || ev.From == nil || ev.From.Username != "blo" || ev.ID == 0 {
			t.Fatalf("%s recibió %+v", nombre, ev)
		}
	}
}

func TestPresenciaListaALosConectados(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	sala := createRoom(t, e, "general")

	ana := dial(t, e, 1, "ana")
	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)

	blo := dial(t, e, 2, "blo")
	send(t, blo, ws.Inbound{Type: ws.TypeJoin, Room: sala})

	ev := waitEvent(t, blo, ws.TypePresence)
	if len(ev.Users) != 2 {
		t.Fatalf("presencia = %+v, se esperaban dos usuarios", ev.Users)
	}
}

func TestIndicadorDeEscritura(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	sala := createRoom(t, e, "general")

	ana := dial(t, e, 1, "ana")
	blo := dial(t, e, 2, "blo")
	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)
	send(t, blo, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, blo, ws.TypeHistory)

	send(t, ana, ws.Inbound{Type: ws.TypeTyping, Room: sala, Typing: ws.Flag(true)})

	ev := waitEvent(t, blo, ws.TypeTyping)
	if ev.From == nil || ev.From.ID != 1 || ev.Typing == nil || !*ev.Typing {
		t.Fatalf("blo recibió %+v", ev)
	}
}

func TestHistorialAlUnirse(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	sala := createRoom(t, e, "general")

	ana := dial(t, e, 1, "ana")
	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)
	send(t, ana, ws.Inbound{Type: ws.TypeMessage, Room: sala, Body: "para el historial"})
	waitEvent(t, ana, ws.TypeMessage)

	blo := dial(t, e, 2, "blo")
	send(t, blo, ws.Inbound{Type: ws.TypeJoin, Room: sala})

	ev := waitEvent(t, blo, ws.TypeHistory)
	if len(ev.Messages) != 1 || ev.Messages[0].Body != "para el historial" {
		t.Fatalf("historial = %+v", ev.Messages)
	}
}

func TestMensajeDirecto(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	ana := dial(t, e, 1, "ana")
	blo := dial(t, e, 2, "blo")

	send(t, ana, ws.Inbound{Type: ws.TypeDirect, To: 2, Body: "solo para ti"})

	ev := waitEvent(t, blo, ws.TypeDirect)
	if ev.Body != "solo para ti" || ev.From == nil || ev.From.ID != 1 {
		t.Fatalf("blo recibió %+v", ev)
	}

	resp := e.do(t, http.MethodGet, "/direct/1/messages", e.token(t, 2, "blo"), nil)
	page := decode[room.Page](t, resp)
	if len(page.Messages) != 1 || page.Messages[0].Body != "solo para ti" {
		t.Fatalf("historial directo = %+v", page.Messages)
	}
}

// Equivale al kill -9 del cliente: se corta el socket sin frame de cierre. El

func TestDesconexionAbruptaLimpiaLaPresencia(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	sala := createRoom(t, e, "general")

	ana := dial(t, e, 1, "ana")
	blo := dial(t, e, 2, "blo")
	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)
	send(t, blo, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, blo, ws.TypeHistory)
	waitEvent(t, ana, ws.TypeJoin)

	if err := blo.NetConn().Close(); err != nil {
		t.Fatalf("cerrando el socket: %v", err)
	}

	if ev := waitEvent(t, ana, ws.TypeLeave); ev.From == nil || ev.From.ID != 2 {
		t.Fatalf("ana recibió %+v, se esperaba la salida de blo", ev)
	}
	waitClients(t, e.hub, 1)
}

func TestSalirDeLaSalaDejaDeRecibir(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	sala := createRoom(t, e, "general")

	ana := dial(t, e, 1, "ana")
	blo := dial(t, e, 2, "blo")
	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)
	send(t, blo, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, blo, ws.TypeHistory)

	send(t, blo, ws.Inbound{Type: ws.TypeLeave, Room: sala})
	waitEvent(t, ana, ws.TypeLeave)

	send(t, ana, ws.Inbound{Type: ws.TypeMessage, Room: sala, Body: "¿queda alguien?"})
	waitEvent(t, ana, ws.TypeMessage)

	send(t, blo, ws.Inbound{Type: ws.TypeMessage, Room: sala, Body: "yo"})
	if ev := nextEvent(t, blo); ev.Type != ws.TypeError || ev.Code != ws.CodeNotInRoom {
		t.Fatalf("blo recibió %+v, se esperaba un error %q", ev, ws.CodeNotInRoom)
	}
}

func TestFrameInvalidoNoTiraLaConexion(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	sala := createRoom(t, e, "general")
	ana := dial(t, e, 1, "ana")

	if err := ana.WriteMessage(websocket.TextMessage, []byte("{esto no es json")); err != nil {
		t.Fatalf("escribiendo: %v", err)
	}
	if ev := waitEvent(t, ana, ws.TypeError); ev.Code != ws.CodeInvalidFrame {
		t.Fatalf("código = %q, se esperaba %q", ev.Code, ws.CodeInvalidFrame)
	}

	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)
}

func TestWebSocketExigeToken(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)

	_, resp, err := websocket.DefaultDialer.Dial(e.wsURL, nil)
	if err == nil {
		t.Fatal("el handshake sin token debería fallar")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("respuesta = %v", resp)
	}
	resp.Body.Close()
}

func TestWebSocketRechazaOrigenNoPermitido(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	target := e.wsURL + "?token=" + url.QueryEscape(e.token(t, 1, "ana"))

	_, resp, err := websocket.DefaultDialer.Dial(target, http.Header{
		"Origin": []string{"https://malicioso.example"},
	})
	if err == nil {
		t.Fatal("un origen fuera de la lista blanca debería rechazarse")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("respuesta = %v", resp)
	}
	resp.Body.Close()

	conn, resp, err := websocket.DefaultDialer.Dial(target, http.Header{"Origin": []string{testOrigin}})
	if err != nil {
		t.Fatalf("dial con origen permitido: %v", err)
	}
	resp.Body.Close()
	conn.Close()
}

// TestRedisComparteSalasEntreInstancias levanta dos servidores independientes

func TestRedisComparteSalasEntreInstancias(t *testing.T) {
	t.Parallel()

	addr := os.Getenv("REDIS_ADDR")
	if addr == "" {
		t.Skip("REDIS_ADDR no está definida: se omite la prueba de escalado horizontal")
	}

	ctx := context.Background()

	channel := "chat:test:" + hub.NewInstanceID()

	busA, err := hub.NewRedisBus(ctx, addr, os.Getenv("REDIS_PASSWORD"), 0, channel)
	if err != nil {
		t.Fatalf("NewRedisBus: %v", err)
	}
	t.Cleanup(func() { busA.Close() })

	busB, err := hub.NewRedisBus(ctx, addr, os.Getenv("REDIS_PASSWORD"), 0, channel)
	if err != nil {
		t.Fatalf("NewRedisBus: %v", err)
	}
	t.Cleanup(func() { busB.Close() })

	instanciaA := newEnv(t, busA)
	instanciaB := newEnv(t, busB)

	sala := createRoom(t, instanciaA, "general")
	createRoom(t, instanciaB, "general")

	ana := dial(t, instanciaA, 1, "ana")
	blo := dial(t, instanciaB, 2, "blo")

	send(t, ana, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, ana, ws.TypeHistory)
	send(t, blo, ws.Inbound{Type: ws.TypeJoin, Room: sala})
	waitEvent(t, blo, ws.TypeHistory)

	if ev := waitEvent(t, ana, ws.TypeJoin); ev.From == nil || ev.From.ID != 2 {
		t.Fatalf("ana recibió %+v, se esperaba el join de blo", ev)
	}

	send(t, ana, ws.Inbound{Type: ws.TypeMessage, Room: sala, Body: "cruzando instancias"})
	if ev := waitEvent(t, blo, ws.TypeMessage); ev.Body != "cruzando instancias" {
		t.Fatalf("blo recibió %+v", ev)
	}
}
