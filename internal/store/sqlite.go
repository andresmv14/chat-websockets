package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"chat-ws/internal/room"
)

//go:embed schema.sql
var schema string

const timeLayout = time.RFC3339Nano

// SQLite implementa la persistencia del chat sobre un archivo SQLite.
type SQLite struct {
	db *sql.DB
}

// OpenSQLite abre la base, aplica los PRAGMA necesarios y crea el esquema.
func OpenSQLite(dsn string) (*SQLite, error) {
	full := fmt.Sprintf(
		"file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)", dsn)

	db, err := sql.Open("sqlite", full)
	if err != nil {
		return nil, fmt.Errorf("abriendo base de datos: %w", err)
	}

	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("conectando a la base de datos: %w", err)
	}
	if _, err := db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("aplicando esquema: %w", err)
	}

	return &SQLite{db: db}, nil
}

// Close cierra la base de datos.
func (s *SQLite) Close() error { return s.db.Close() }

// CreateRoom inserta una sala. Devuelve ErrRoomExists si el slug ya está usado.
func (s *SQLite) CreateRoom(ctx context.Context, r room.Room) (room.Room, error) {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO rooms (id, name, created_by, created_at) VALUES (?, ?, ?, ?)`,
		r.ID, r.Name, r.CreatedBy, r.CreatedAt.UTC().Format(timeLayout))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: rooms.id") {
			return room.Room{}, ErrRoomExists
		}
		return room.Room{}, fmt.Errorf("insertando sala: %w", err)
	}
	return r, nil
}

// ListRooms devuelve todas las salas ordenadas por nombre.
func (s *SQLite) ListRooms(ctx context.Context) ([]room.Room, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, created_by, created_at FROM rooms ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("listando salas: %w", err)
	}
	defer rows.Close()

	rooms := make([]room.Room, 0, 16)
	for rows.Next() {
		r, err := scanRoom(rows)
		if err != nil {
			return nil, err
		}
		rooms = append(rooms, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recorriendo salas: %w", err)
	}

	return rooms, nil
}

// RoomByID busca una sala por su identificador.
func (s *SQLite) RoomByID(ctx context.Context, id string) (room.Room, error) {
	row := s.db.QueryRowContext(ctx,
		`SELECT id, name, created_by, created_at FROM rooms WHERE id = ?`, id)
	return scanRoom(row)
}

// SaveMessage persiste un mensaje de sala o directo y devuelve la copia

func (s *SQLite) SaveMessage(ctx context.Context, m room.Message) (room.Message, error) {
	if m.SentAt.IsZero() {
		m.SentAt = time.Now()
	}
	m.SentAt = m.SentAt.UTC()

	var roomID any
	if m.RoomID != "" {
		roomID = m.RoomID
	}

	res, err := s.db.ExecContext(ctx,
		`INSERT INTO messages (room_id, recipient_id, sender_id, sender_name, body, created_at)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		roomID, m.RecipientID, m.SenderID, m.Sender, m.Body, m.SentAt.Format(timeLayout))
	if err != nil {
		if strings.Contains(err.Error(), "FOREIGN KEY constraint failed") {
			return room.Message{}, ErrNotFound
		}
		return room.Message{}, fmt.Errorf("guardando mensaje: %w", err)
	}

	id, err := res.LastInsertId()
	if err != nil {
		return room.Message{}, fmt.Errorf("obteniendo id: %w", err)
	}

	m.ID = id
	return m, nil
}

// RoomHistory devuelve hasta limit mensajes de la sala anteriores al cursor.

func (s *SQLite) RoomHistory(ctx context.Context, roomID, before string, limit int) (room.Page, error) {
	cursor, err := parseCursor(before)
	if err != nil {
		return room.Page{}, err
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT id, room_id, recipient_id, sender_id, sender_name, body, created_at
		 FROM messages
		 WHERE room_id = ? AND id < ?
		 ORDER BY id DESC
		 LIMIT ?`,
		roomID, cursor, limit)
	if err != nil {
		return room.Page{}, fmt.Errorf("leyendo historial: %w", err)
	}

	return collectPage(rows, limit)
}

// DirectHistory devuelve la conversación privada entre dos usuarios, en

func (s *SQLite) DirectHistory(ctx context.Context, userA, userB int64, before string, limit int) (room.Page, error) {
	cursor, err := parseCursor(before)
	if err != nil {
		return room.Page{}, err
	}

	rows, err := s.db.QueryContext(ctx,
		`SELECT id, room_id, recipient_id, sender_id, sender_name, body, created_at
		 FROM messages
		 WHERE room_id IS NULL
		   AND ((sender_id = ? AND recipient_id = ?) OR (sender_id = ? AND recipient_id = ?))
		   AND id < ?
		 ORDER BY id DESC
		 LIMIT ?`,
		userA, userB, userB, userA, cursor, limit)
	if err != nil {
		return room.Page{}, fmt.Errorf("leyendo mensajes directos: %w", err)
	}

	return collectPage(rows, limit)
}

// ErrInvalidCursor indica un valor de ?before= que no es un id de mensaje.
var ErrInvalidCursor = errors.New("cursor inválido")

func parseCursor(before string) (int64, error) {
	if before == "" {
		return int64(1)<<62 - 1, nil
	}
	id, err := strconv.ParseInt(before, 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("%w: %q no es un id de mensaje", ErrInvalidCursor, before)
	}
	return id, nil
}

func collectPage(rows *sql.Rows, limit int) (room.Page, error) {
	defer rows.Close()

	msgs := make([]room.Message, 0, limit)
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return room.Page{}, err
		}
		msgs = append(msgs, m)
	}
	if err := rows.Err(); err != nil {
		return room.Page{}, fmt.Errorf("recorriendo mensajes: %w", err)
	}

	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}

	page := room.Page{Messages: msgs}

	if len(msgs) == limit && limit > 0 {
		page.NextBefore = strconv.FormatInt(msgs[0].ID, 10)
	}
	return page, nil
}

type scanner interface {
	Scan(dest ...any) error
}

func scanRoom(sc scanner) (room.Room, error) {
	var (
		r         room.Room
		createdAt string
	)

	err := sc.Scan(&r.ID, &r.Name, &r.CreatedBy, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return room.Room{}, ErrNotFound
	}
	if err != nil {
		return room.Room{}, fmt.Errorf("leyendo sala: %w", err)
	}

	if r.CreatedAt, err = parseTime(createdAt); err != nil {
		return room.Room{}, err
	}
	return r, nil
}

func scanMessage(sc scanner) (room.Message, error) {
	var (
		m         room.Message
		roomID    sql.NullString
		createdAt string
	)

	err := sc.Scan(&m.ID, &roomID, &m.RecipientID, &m.SenderID, &m.Sender, &m.Body, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return room.Message{}, ErrNotFound
	}
	if err != nil {
		return room.Message{}, fmt.Errorf("leyendo mensaje: %w", err)
	}

	m.RoomID = roomID.String
	if m.SentAt, err = parseTime(createdAt); err != nil {
		return room.Message{}, err
	}
	return m, nil
}

func parseTime(raw string) (time.Time, error) {
	t, err := time.Parse(timeLayout, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("fecha inválida %q: %w", raw, err)
	}
	return t.UTC(), nil
}
