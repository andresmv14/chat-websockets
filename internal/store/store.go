// Package store persiste salas y mensajes. Es la única capa que escribe SQL.
package store

import "errors"

var (
	// ErrNotFound indica que la fila pedida no existe.
	ErrNotFound = errors.New("no encontrado")
	// ErrRoomExists indica que ya hay una sala con ese identificador.
	ErrRoomExists = errors.New("la sala ya existe")
)
