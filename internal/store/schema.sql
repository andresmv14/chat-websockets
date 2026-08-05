-- Esquema del servicio de chat.
-- Se aplica al arrancar; todas las sentencias son idempotentes.

CREATE TABLE IF NOT EXISTS rooms (
    id         TEXT    PRIMARY KEY,
    name       TEXT    NOT NULL,
    created_by INTEGER NOT NULL,
    created_at TEXT    NOT NULL
);

-- Mensajes de sala y directos comparten tabla: mismo ciclo de vida y misma
-- consulta paginada. Un mensaje de sala tiene room_id; uno directo tiene
-- recipient_id. El CHECK impide que se guarde un híbrido sin destino.
CREATE TABLE IF NOT EXISTS messages (
    id           INTEGER PRIMARY KEY AUTOINCREMENT,
    room_id      TEXT    REFERENCES rooms (id) ON DELETE CASCADE,
    recipient_id INTEGER NOT NULL DEFAULT 0,
    sender_id    INTEGER NOT NULL,
    sender_name  TEXT    NOT NULL,
    body         TEXT    NOT NULL,
    created_at   TEXT    NOT NULL,
    CHECK ((room_id IS NOT NULL) <> (recipient_id <> 0))
);

-- id DESC en el índice: el historial siempre se lee del más reciente hacia
-- atrás con un cursor sobre id.
CREATE INDEX IF NOT EXISTS idx_messages_room ON messages (room_id, id DESC);
CREATE INDEX IF NOT EXISTS idx_messages_direct ON messages (recipient_id, sender_id, id DESC);
