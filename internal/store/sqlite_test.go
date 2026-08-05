package store

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"chat-ws/internal/room"
)

func newTestStore(t *testing.T) *SQLite {
	t.Helper()

	db, err := OpenSQLite(filepath.Join(t.TempDir(), "chat.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	return db
}

func mustCreateRoom(t *testing.T, db *SQLite, name string) room.Room {
	t.Helper()

	r, err := room.New(name, 1, time.Now())
	if err != nil {
		t.Fatalf("room.New: %v", err)
	}
	created, err := db.CreateRoom(context.Background(), r)
	if err != nil {
		t.Fatalf("CreateRoom: %v", err)
	}
	return created
}

func TestCreateRoomRechazaDuplicados(t *testing.T) {
	t.Parallel()

	db := newTestStore(t)
	mustCreateRoom(t, db, "General")

	otra, err := room.New("general", 2, time.Now())
	if err != nil {
		t.Fatalf("room.New: %v", err)
	}
	if _, err := db.CreateRoom(context.Background(), otra); !errors.Is(err, ErrRoomExists) {
		t.Fatalf("error = %v, se esperaba ErrRoomExists", err)
	}
}

func TestRoomByIDDevuelveErrNotFound(t *testing.T) {
	t.Parallel()

	db := newTestStore(t)
	if _, err := db.RoomByID(context.Background(), "fantasma"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, se esperaba ErrNotFound", err)
	}
}

func TestListRoomsOrdenaPorNombre(t *testing.T) {
	t.Parallel()

	db := newTestStore(t)
	mustCreateRoom(t, db, "zeta")
	mustCreateRoom(t, db, "alfa")

	rooms, err := db.ListRooms(context.Background())
	if err != nil {
		t.Fatalf("ListRooms: %v", err)
	}
	if len(rooms) != 2 || rooms[0].Name != "alfa" || rooms[1].Name != "zeta" {
		t.Fatalf("salas = %+v", rooms)
	}
}

func TestSaveMessageEnSalaInexistente(t *testing.T) {
	t.Parallel()

	db := newTestStore(t)
	_, err := db.SaveMessage(context.Background(), room.Message{
		RoomID: "fantasma", SenderID: 1, Sender: "ana", Body: "hola",
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("error = %v, se esperaba ErrNotFound", err)
	}
}

func TestRoomHistoryPaginaHaciaAtrasConCursor(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	db := newTestStore(t)
	mustCreateRoom(t, db, "general")

	const total = 12
	for i := range total {
		if _, err := db.SaveMessage(ctx, room.Message{
			RoomID:   "general",
			SenderID: 1,
			Sender:   "ana",
			Body:     strconv.Itoa(i),
			SentAt:   time.Now(),
		}); err != nil {
			t.Fatalf("SaveMessage: %v", err)
		}
	}

	primera, err := db.RoomHistory(ctx, "general", "", 5)
	if err != nil {
		t.Fatalf("RoomHistory: %v", err)
	}
	if len(primera.Messages) != 5 {
		t.Fatalf("mensajes = %d, se esperaban 5", len(primera.Messages))
	}

	if primera.Messages[0].Body != "7" || primera.Messages[4].Body != "11" {
		t.Fatalf("primera página = %v", bodies(primera.Messages))
	}
	if primera.NextBefore == "" {
		t.Fatal("la primera página debería ofrecer cursor")
	}

	segunda, err := db.RoomHistory(ctx, "general", primera.NextBefore, 5)
	if err != nil {
		t.Fatalf("RoomHistory: %v", err)
	}
	if segunda.Messages[0].Body != "2" || segunda.Messages[4].Body != "6" {
		t.Fatalf("segunda página = %v", bodies(segunda.Messages))
	}

	tercera, err := db.RoomHistory(ctx, "general", segunda.NextBefore, 5)
	if err != nil {
		t.Fatalf("RoomHistory: %v", err)
	}
	if len(tercera.Messages) != 2 {
		t.Fatalf("tercera página = %v", bodies(tercera.Messages))
	}

	if tercera.NextBefore != "" {
		t.Fatalf("cursor = %q, se esperaba vacío", tercera.NextBefore)
	}
}

func TestRoomHistoryRechazaCursorInvalido(t *testing.T) {
	t.Parallel()

	db := newTestStore(t)
	mustCreateRoom(t, db, "general")

	if _, err := db.RoomHistory(context.Background(), "general", "ayer", 5); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("error = %v, se esperaba ErrInvalidCursor", err)
	}
}

func TestDirectHistoryIncluyeLosDosSentidos(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	db := newTestStore(t)
	mustCreateRoom(t, db, "general")

	guardar := func(from, to int64, body string) {
		t.Helper()
		if _, err := db.SaveMessage(ctx, room.Message{
			RecipientID: to, SenderID: from, Sender: "u", Body: body, SentAt: time.Now(),
		}); err != nil {
			t.Fatalf("SaveMessage: %v", err)
		}
	}

	guardar(1, 2, "hola")
	guardar(2, 1, "qué tal")
	guardar(1, 3, "otro hilo")
	if _, err := db.SaveMessage(ctx, room.Message{
		RoomID: "general", SenderID: 1, Sender: "ana", Body: "público",
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	page, err := db.DirectHistory(ctx, 1, 2, "", 50)
	if err != nil {
		t.Fatalf("DirectHistory: %v", err)
	}
	if got := bodies(page.Messages); len(got) != 2 || got[0] != "hola" || got[1] != "qué tal" {
		t.Fatalf("conversación = %v", got)
	}
}

func bodies(msgs []room.Message) []string {
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, m.Body)
	}
	return out
}
