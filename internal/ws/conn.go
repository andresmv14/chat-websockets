package ws

import (
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Parámetros del control de vida de la conexión.
const (
	// PongWait es lo que se espera un pong antes de dar la conexión por muerta.

	PongWait = 20 * time.Second
	// PingPeriod debe ser menor que PongWait para que siempre haya un ping en

	PingPeriod = 15 * time.Second
	// WriteWait acota lo que se bloquea WritePump con un cliente que no drena

	WriteWait = 10 * time.Second
	// MaxFrameBytes limita el frame de entrada. Un mensaje de 4000 runas cabe

	MaxFrameBytes = 32 << 10
)

var (
	// ErrConnClosed indica que la conexión ya está cerrada. No es una anomalía:

	ErrConnClosed = errors.New("conexión cerrada")
	// ErrBufferFull indica que el cliente no drena su cola. Sí es una anomalía

	ErrBufferFull = errors.New("buffer de salida lleno")
)

// Conn envuelve una conexión WebSocket con su goroutine de escritura.

type Conn struct {
	conn   *websocket.Conn
	send   chan []byte
	logger *slog.Logger

	closeOnce sync.Once
	done      chan struct{}
}

// NewConn prepara la conexión: límites de lectura, deadline inicial y el

func NewConn(c *websocket.Conn, sendBuffer int, logger *slog.Logger) *Conn {
	c.SetReadLimit(MaxFrameBytes)

	if err := c.SetReadDeadline(time.Now().Add(PongWait)); err != nil {
		logger.Warn("no se pudo fijar el deadline de lectura", "error", err)
	}
	c.SetPongHandler(func(string) error {
		return c.SetReadDeadline(time.Now().Add(PongWait))
	})

	return &Conn{
		conn:   c,
		send:   make(chan []byte, sendBuffer),
		logger: logger,
		done:   make(chan struct{}),
	}
}

// RemoteAddr devuelve la dirección del cliente, para logs.
func (c *Conn) RemoteAddr() string { return c.conn.RemoteAddr().String() }

// Send encola un frame ya serializado. Devuelve ErrConnClosed o ErrBufferFull;

func (c *Conn) Send(payload []byte) error {
	select {
	case <-c.done:
		return ErrConnClosed
	default:
	}

	select {
	case c.send <- payload:
		return nil
	default:
		return ErrBufferFull
	}
}

// Close pide el cierre ordenado. Es idempotente y se puede llamar desde

func (c *Conn) Close() {
	c.closeOnce.Do(func() { close(c.done) })
}

// ReadPump lee frames hasta que la conexión muere y entrega cada uno válido a

func (c *Conn) ReadPump(handle func(Inbound)) {
	defer c.Close()

	for {
		_, payload, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				c.logger.Debug("lectura interrumpida", "remote", c.RemoteAddr(), "error", err)
			}
			return
		}

		var in Inbound
		if err := json.Unmarshal(payload, &in); err != nil {
			c.sendError(CodeInvalidFrame, "el frame no es JSON válido")
			continue
		}

		if code, err := in.Validate(); err != nil {
			c.sendError(code, err.Error())
			continue
		}

		handle(in)
	}
}

// WritePump vacía el buffer de salida y manda pings periódicos. Es la única

func (c *Conn) WritePump() {
	ticker := time.NewTicker(PingPeriod)
	defer func() {
		ticker.Stop()
		c.conn.Close()
	}()

	for {
		select {
		case payload := <-c.send:
			if err := c.write(websocket.TextMessage, payload); err != nil {
				return
			}

		case <-ticker.C:

			if err := c.write(websocket.PingMessage, nil); err != nil {
				return
			}

		case <-c.done:

			deadline := time.Now().Add(WriteWait)
			if err := c.conn.SetWriteDeadline(deadline); err != nil {
				return
			}
			frame := websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")
			if err := c.conn.WriteControl(websocket.CloseMessage, frame, deadline); err != nil {
				c.logger.Debug("no se pudo enviar el frame de cierre", "remote", c.RemoteAddr(), "error", err)
			}
			return
		}
	}
}

func (c *Conn) write(messageType int, payload []byte) error {
	if err := c.conn.SetWriteDeadline(time.Now().Add(WriteWait)); err != nil {
		return err
	}
	return c.conn.WriteMessage(messageType, payload)
}

func (c *Conn) sendError(code, message string) {
	payload, err := Encode(ErrorEvent(code, message))
	if err != nil {
		c.logger.Error("codificando error de protocolo", "error", err)
		return
	}
	if err := c.Send(payload); err != nil {
		c.logger.Debug("no se pudo encolar el error de protocolo",
			"remote", c.RemoteAddr(), "codigo", code, "error", err)
	}
}
