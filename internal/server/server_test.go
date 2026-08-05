package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"chat-ws/internal/auth"
	"chat-ws/internal/hub"
	"chat-ws/internal/room"
	"chat-ws/internal/store"
)

const (
	testSecret = "secreto-de-pruebas-con-mas-de-32-caracteres"
	testIssuer = "auth-jwt"
	testOrigin = "https://chat.example.com"
)

// env es un servidor completo en memoria: store real, hub en marcha y HTTP de
// prueba. Los tests hablan con él como lo haría un cliente.
type env struct {
	ts     *httptest.Server
	store  *store.SQLite
	hub    *hub.Hub
	tokens *auth.Manager
	wsURL  string
}

func newEnv(t *testing.T, bus hub.Bus) *env {
	t.Helper()

	db, err := store.OpenSQLite(filepath.Join(t.TempDir(), "chat.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := hub.New(hub.Config{SendBuffer: 32}, db, bus, logger)

	hubCtx, stopHub := context.WithCancel(context.Background())
	hubDone := make(chan struct{})
	go func() {
		defer close(hubDone)
		h.Run(hubCtx)
	}()

	tokens := auth.NewManager([]byte(testSecret), testIssuer, time.Hour)
	cfg := Config{
		JWTSecret:      []byte(testSecret),
		JWTIssuer:      testIssuer,
		AccessTTL:      time.Hour,
		AllowedOrigins: []string{testOrigin},
		SendBuffer:     32,
	}
	ts := httptest.NewServer(New(cfg, db, h, tokens, logger).Handler())

	t.Cleanup(func() {
		stopHub()
		<-hubDone
		ts.Close()
		db.Close()
	})

	return &env{
		ts:     ts,
		store:  db,
		hub:    h,
		tokens: tokens,
		wsURL:  "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws",
	}
}

func (e *env) token(t *testing.T, userID int64, name string) string {
	t.Helper()

	raw, err := e.tokens.NewAccessToken(userID, name, auth.RoleUser)
	if err != nil {
		t.Fatalf("NewAccessToken: %v", err)
	}
	return raw
}

func (e *env) do(t *testing.T, method, path, token string, body any) *http.Response {
	t.Helper()

	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequest(method, e.ts.URL+path, reader)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := e.ts.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	t.Cleanup(func() { resp.Body.Close() })

	return resp
}

func decode[T any](t *testing.T, resp *http.Response) T {
	t.Helper()

	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("respuesta ilegible: %v", err)
	}
	return out
}

func TestCrearSala(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	token := e.token(t, 1, "ana")

	resp := e.do(t, http.MethodPost, "/rooms", token, map[string]string{"name": "Sala General"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("estado = %d, se esperaba 201", resp.StatusCode)
	}
	created := decode[room.Room](t, resp)
	if created.ID != "sala-general" || created.CreatedBy != 1 {
		t.Fatalf("sala = %+v", created)
	}

	dup := e.do(t, http.MethodPost, "/rooms", token, map[string]string{"name": "sala general"})
	if dup.StatusCode != http.StatusConflict {
		t.Fatalf("estado = %d, se esperaba 409", dup.StatusCode)
	}

	list := e.do(t, http.MethodGet, "/rooms", token, nil)
	rooms := decode[struct {
		Rooms []room.Room `json:"rooms"`
	}](t, list)
	if len(rooms.Rooms) != 1 || rooms.Rooms[0].ID != "sala-general" {
		t.Fatalf("salas = %+v", rooms.Rooms)
	}
}

func TestCrearSalaValidaLaEntrada(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	token := e.token(t, 1, "ana")

	tests := []struct {
		nombre string
		cuerpo any
		quiero int
	}{
		{nombre: "nombre vacío", cuerpo: map[string]string{"name": "  "}, quiero: http.StatusBadRequest},
		{nombre: "nombre sin caracteres usables", cuerpo: map[string]string{"name": "!!!"}, quiero: http.StatusBadRequest},
		{nombre: "campo desconocido", cuerpo: map[string]string{"nombre": "sala"}, quiero: http.StatusBadRequest},
	}

	for _, tc := range tests {
		t.Run(tc.nombre, func(t *testing.T) {
			resp := e.do(t, http.MethodPost, "/rooms", token, tc.cuerpo)
			if resp.StatusCode != tc.quiero {
				t.Fatalf("estado = %d, se esperaba %d", resp.StatusCode, tc.quiero)
			}
		})
	}
}

func TestEndpointsExigenToken(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)

	for _, path := range []string{"/rooms", "/rooms/general/messages", "/direct/2/messages"} {
		resp := e.do(t, http.MethodGet, path, "", nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("GET %s = %d, se esperaba 401", path, resp.StatusCode)
		}
		if resp.Header.Get("WWW-Authenticate") == "" {
			t.Errorf("GET %s: falta la cabecera WWW-Authenticate", path)
		}
	}
}

func TestTokenExpiradoSeDistingueDeInvalido(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)

	pasado := e.tokens.WithClock(func() time.Time { return time.Now().Add(-2 * time.Hour) })
	expirado, err := pasado.NewAccessToken(1, "ana", auth.RoleUser)
	if err != nil {
		t.Fatalf("NewAccessToken: %v", err)
	}

	resp := e.do(t, http.MethodGet, "/rooms", expirado, nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("estado = %d, se esperaba 401", resp.StatusCode)
	}
	body := decode[errorResponse](t, resp)
	if body.Error.Code != "token_expired" {
		t.Fatalf("código = %q, se esperaba token_expired", body.Error.Code)
	}
}

func TestHistorialPaginadoPorCursor(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	e := newEnv(t, nil)
	token := e.token(t, 1, "ana")

	sala, err := room.New("general", 1, time.Now())
	if err != nil {
		t.Fatalf("room.New: %v", err)
	}
	if _, err := e.store.CreateRoom(ctx, sala); err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	for i := range 5 {
		if _, err := e.store.SaveMessage(ctx, room.Message{
			RoomID: "general", SenderID: 1, Sender: "ana", Body: string(rune('a' + i)),
		}); err != nil {
			t.Fatalf("SaveMessage: %v", err)
		}
	}

	resp := e.do(t, http.MethodGet, "/rooms/general/messages?limit=2", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("estado = %d, se esperaba 200", resp.StatusCode)
	}
	page := decode[room.Page](t, resp)
	if len(page.Messages) != 2 || page.Messages[1].Body != "e" {
		t.Fatalf("página = %+v", page.Messages)
	}
	if page.NextBefore == "" {
		t.Fatal("falta el cursor")
	}

	anterior := e.do(t, http.MethodGet, "/rooms/general/messages?limit=2&before="+page.NextBefore, token, nil)
	older := decode[room.Page](t, anterior)
	if len(older.Messages) != 2 || older.Messages[1].Body != "c" {
		t.Fatalf("página anterior = %+v", older.Messages)
	}
}

func TestHistorialRechazaEntradasInvalidas(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)
	token := e.token(t, 1, "ana")

	tests := []struct {
		nombre string
		path   string
		quiero int
	}{
		{nombre: "sala inexistente", path: "/rooms/fantasma/messages", quiero: http.StatusNotFound},
		{nombre: "sala con formato inválido", path: "/rooms/Sala/messages", quiero: http.StatusBadRequest},
		{nombre: "cursor no numérico", path: "/rooms/general/messages?before=ayer", quiero: http.StatusBadRequest},
		{nombre: "limit fuera de rango", path: "/rooms/general/messages?limit=9999", quiero: http.StatusBadRequest},
		{nombre: "usuario inválido en directos", path: "/direct/cero/messages", quiero: http.StatusBadRequest},
	}

	sala, err := room.New("general", 1, time.Now())
	if err != nil {
		t.Fatalf("room.New: %v", err)
	}
	if _, err := e.store.CreateRoom(context.Background(), sala); err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}

	for _, tc := range tests {
		t.Run(tc.nombre, func(t *testing.T) {
			resp := e.do(t, http.MethodGet, tc.path, token, nil)
			if resp.StatusCode != tc.quiero {
				t.Fatalf("estado = %d, se esperaba %d", resp.StatusCode, tc.quiero)
			}
		})
	}
}

func TestHealthzInformaDelHub(t *testing.T) {
	t.Parallel()

	e := newEnv(t, nil)

	resp := e.do(t, http.MethodGet, "/healthz", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("estado = %d, se esperaba 200", resp.StatusCode)
	}
	body := decode[struct {
		Status   string    `json:"status"`
		Instance string    `json:"instance"`
		Hub      hub.Stats `json:"hub"`
	}](t, resp)
	if body.Status != "ok" || body.Instance == "" {
		t.Fatalf("respuesta = %+v", body)
	}
}
