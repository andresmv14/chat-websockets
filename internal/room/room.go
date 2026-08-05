// Package room define el dominio del chat: salas, mensajes y las reglas de

package room

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Límites del dominio. El del cuerpo protege memoria y base de datos; el del

const (
	MaxBodyLen = 4000
	MaxNameLen = 64
	// HistoryLimit es cuántos mensajes recibe un usuario al unirse a una sala.
	HistoryLimit = 50
	// MaxHistoryLimit acota lo que puede pedir un cliente en /rooms/{id}/messages.
	MaxHistoryLimit = 200
)

var (
	// ErrInvalidName indica un nombre de sala vacío o demasiado largo.
	ErrInvalidName = errors.New("nombre de sala inválido")
	// ErrInvalidID indica un identificador de sala fuera del alfabeto permitido.
	ErrInvalidID = errors.New("identificador de sala inválido")
	// ErrEmptyBody indica un mensaje sin contenido útil.
	ErrEmptyBody = errors.New("el mensaje está vacío")
	// ErrBodyTooLong indica un mensaje por encima de MaxBodyLen.
	ErrBodyTooLong = errors.New("el mensaje es demasiado largo")
)

// Room es una sala de chat. El ID es un slug estable derivado del nombre: se

type Room struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	CreatedBy int64     `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// Message es un mensaje persistido. RoomID vacío y RecipientID distinto de cero

type Message struct {
	ID          int64     `json:"id"`
	RoomID      string    `json:"room,omitempty"`
	RecipientID int64     `json:"to,omitempty"`
	SenderID    int64     `json:"sender_id"`
	Sender      string    `json:"sender"`
	Body        string    `json:"body"`
	SentAt      time.Time `json:"sent_at"`
}

// Page es una página de historial ordenada cronológicamente. NextBefore es el

type Page struct {
	Messages   []Message `json:"messages"`
	NextBefore string    `json:"next_before,omitempty"`
}

// New construye una sala validando el nombre y derivando su identificador.
func New(name string, createdBy int64, at time.Time) (Room, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxNameLen {
		return Room{}, fmt.Errorf("%w: entre 1 y %d caracteres", ErrInvalidName, MaxNameLen)
	}

	id, err := SlugID(name)
	if err != nil {
		return Room{}, err
	}

	return Room{ID: id, Name: name, CreatedBy: createdBy, CreatedAt: at.UTC()}, nil
}

// SlugID convierte un nombre en identificador: minúsculas, y todo lo que no sea

func SlugID(name string) (string, error) {
	var b strings.Builder
	lastDash := true

	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}

	id := strings.Trim(b.String(), "-")
	if id == "" || len(id) > MaxNameLen {
		return "", fmt.Errorf("%w: %q no produce un slug usable", ErrInvalidID, name)
	}
	return id, nil
}

// ValidID comprueba un identificador que llega del cliente (path o frame) sin

func ValidID(id string) bool {
	if id == "" || len(id) > MaxNameLen {
		return false
	}
	for i := range len(id) {
		c := id[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
		default:
			return false
		}
	}
	return true
}

// CleanBody normaliza y valida el cuerpo de un mensaje.
func CleanBody(body string) (string, error) {
	body = strings.TrimSpace(body)
	if body == "" {
		return "", ErrEmptyBody
	}
	if utf8.RuneCountInString(body) > MaxBodyLen {
		return "", fmt.Errorf("%w: máximo %d caracteres", ErrBodyTooLong, MaxBodyLen)
	}
	if !utf8.ValidString(body) {
		return "", fmt.Errorf("%w: contiene UTF-8 inválido", ErrEmptyBody)
	}
	return body, nil
}
