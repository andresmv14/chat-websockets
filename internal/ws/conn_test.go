package ws

import (
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func newEchoServer(t *testing.T) (*httptest.Server, chan struct{}) {
	t.Helper()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	up := NewUpgrader(nil)
	cerrada := make(chan struct{}, 1)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}

		conn := NewConn(raw, 4, logger)
		go conn.WritePump()

		conn.ReadPump(func(in Inbound) {
			payload, err := Encode(Event{Type: TypeMessage, Room: in.Room, Body: in.Body})
			if err != nil {
				return
			}
			if err := conn.Send(payload); err != nil {
				t.Errorf("Send: %v", err)
			}
		})

		conn.Close()
		cerrada <- struct{}{}
	}))
	t.Cleanup(ts.Close)

	return ts, cerrada
}

func dialEcho(t *testing.T, ts *httptest.Server) *websocket.Conn {
	t.Helper()

	conn, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	resp.Body.Close()
	t.Cleanup(func() { conn.Close() })

	return conn
}

func TestConnEntregaLoQueSeEncola(t *testing.T) {
	t.Parallel()

	ts, _ := newEchoServer(t)
	conn := dialEcho(t, ts)

	if err := conn.WriteJSON(Inbound{Type: TypeMessage, Room: "general", Body: "hola"}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}

	var ev Event
	if err := conn.ReadJSON(&ev); err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if ev.Type != TypeMessage || ev.Body != "hola" {
		t.Fatalf("evento = %+v", ev)
	}
}

// Un frame ilegible produce un error de protocolo pero no tumba la sesión: el

func TestConnSobreviveAUnFrameInvalido(t *testing.T) {
	t.Parallel()

	ts, _ := newEchoServer(t)
	conn := dialEcho(t, ts)

	if err := conn.WriteMessage(websocket.TextMessage, []byte("{ roto")); err != nil {
		t.Fatalf("WriteMessage: %v", err)
	}
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("SetReadDeadline: %v", err)
	}

	var ev Event
	if err := conn.ReadJSON(&ev); err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if ev.Type != TypeError || ev.Code != CodeInvalidFrame {
		t.Fatalf("evento = %+v", ev)
	}

	if err := conn.WriteJSON(Inbound{Type: "borrar"}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if err := conn.ReadJSON(&ev); err != nil {
		t.Fatalf("ReadJSON: %v", err)
	}
	if ev.Code != CodeInvalidFrame {
		t.Fatalf("código = %q", ev.Code)
	}
}

// Al cerrar el cliente, la goroutine de lectura del servidor termina y arrastra

func TestConnCierreDelClienteTerminaLosPumps(t *testing.T) {
	t.Parallel()

	ts, cerrada := newEchoServer(t)
	conn := dialEcho(t, ts)

	frame := websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")
	if err := conn.WriteControl(websocket.CloseMessage, frame, time.Now().Add(2*time.Second)); err != nil {
		t.Fatalf("WriteControl: %v", err)
	}

	select {
	case <-cerrada:
	case <-time.After(5 * time.Second):
		t.Fatal("el servidor no cerró la conexión")
	}
}

func TestSendTrasCloseDevuelveErrConnClosed(t *testing.T) {
	t.Parallel()

	ts, _ := newEchoServer(t)
	raw, resp, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	resp.Body.Close()
	defer raw.Close()

	conn := NewConn(raw, 1, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := conn.Send([]byte(`{"type":"message"}`)); err != nil {
		t.Fatalf("Send con buffer libre: %v", err)
	}

	if err := conn.Send([]byte(`{"type":"message"}`)); !errors.Is(err, ErrBufferFull) {
		t.Fatalf("error = %v, se esperaba ErrBufferFull", err)
	}

	conn.Close()
	if err := conn.Send([]byte(`{"type":"message"}`)); !errors.Is(err, ErrConnClosed) {
		t.Fatalf("error = %v, se esperaba ErrConnClosed", err)
	}
}
