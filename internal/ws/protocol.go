// Package ws implementa el transporte WebSocket: el protocolo JSON, el

package ws

import (
	"encoding/json"
	"fmt"
	"time"

	"chat-ws/internal/auth"
	"chat-ws/internal/room"
)

// Type es el discriminador del protocolo: el campo "type" de cada frame.
type Type string

// Tipos que envía el cliente.
const (
	TypeMessage Type = "message"
	TypeTyping  Type = "typing"
	TypeJoin    Type = "join"
	TypeLeave   Type = "leave"
	TypeDirect  Type = "direct"
)

// Tipos que solo envía el servidor.
const (
	TypePresence Type = "presence"
	TypeHistory  Type = "history"
	TypeError    Type = "error"
)

// Códigos de error del protocolo. Son estables: el cliente los compara.
const (
	CodeInvalidFrame = "invalid_frame"
	CodeInvalidRoom  = "invalid_room"
	CodeRoomNotFound = "room_not_found"
	CodeNotInRoom    = "not_in_room"
	CodeInvalidBody  = "invalid_body"
	CodeInvalidUser  = "invalid_user"
	CodeInternal     = "internal_error"
)

// Inbound es un frame recibido del cliente. Los campos opcionales dependen del

type Inbound struct {
	Type Type `json:"type"`

	Room string `json:"room,omitempty"`

	To int64 `json:"to,omitempty"`

	Body string `json:"body,omitempty"`

	Typing *bool `json:"typing,omitempty"`
}

// Event es un frame que el servidor envía al cliente. Es una estructura única

type Event struct {
	Type Type   `json:"type"`
	Room string `json:"room,omitempty"`

	From *auth.Identity `json:"from,omitempty"`

	To *auth.Identity `json:"to,omitempty"`

	ID         int64           `json:"id,omitempty"`
	Body       string          `json:"body,omitempty"`
	Typing     *bool           `json:"typing,omitempty"`
	SentAt     time.Time       `json:"sent_at,omitzero"`
	Users      []auth.Identity `json:"users,omitempty"`
	Messages   []room.Message  `json:"messages,omitempty"`
	NextBefore string          `json:"next_before,omitempty"`
	Code       string          `json:"code,omitempty"`
	Message    string          `json:"message,omitempty"`
}

// Validate comprueba la forma del frame antes de que llegue al hub, de modo que

func (in Inbound) Validate() (string, error) {
	switch in.Type {
	case TypeJoin, TypeLeave, TypeTyping, TypeMessage:
		if !room.ValidID(in.Room) {
			return CodeInvalidRoom, fmt.Errorf("sala %q inválida", in.Room)
		}
		if in.Type == TypeMessage && in.Body == "" {
			return CodeInvalidBody, room.ErrEmptyBody
		}
		return "", nil
	case TypeDirect:
		if in.To <= 0 {
			return CodeInvalidUser, fmt.Errorf("destinatario %d inválido", in.To)
		}
		if in.Body == "" {
			return CodeInvalidBody, room.ErrEmptyBody
		}
		return "", nil
	default:
		return CodeInvalidFrame, fmt.Errorf("tipo de frame desconocido: %q", in.Type)
	}
}

// Encode serializa un evento. El error se propaga en vez de ignorarse porque un

func Encode(ev Event) ([]byte, error) {
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("codificando evento %s: %w", ev.Type, err)
	}
	return payload, nil
}

// ErrorEvent construye el frame de error del protocolo.
func ErrorEvent(code, message string) Event {
	return Event{Type: TypeError, Code: code, Message: message}
}

// Flag devuelve un puntero a b. Existe para poder rellenar Event.Typing en una

func Flag(b bool) *bool { return &b }
