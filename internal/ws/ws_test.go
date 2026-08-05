package ws

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestCheckOriginAplicaListaBlanca(t *testing.T) {
	t.Parallel()

	up := NewUpgrader([]string{"https://chat.example.com", "http://localhost:3000/"})

	tests := []struct {
		nombre string
		origin string
		host   string
		quiero bool
	}{
		{nombre: "sin origin (cliente nativo)", origin: "", host: "chat.example.com", quiero: true},
		{nombre: "origen permitido", origin: "https://chat.example.com", host: "chat.example.com", quiero: true},
		{nombre: "permitido con barra final en la config", origin: "http://localhost:3000", host: "x", quiero: true},
		{nombre: "mayúsculas", origin: "https://CHAT.example.com", host: "x", quiero: true},
		{nombre: "mismo host que el servidor", origin: "http://localhost:8080", host: "localhost:8080", quiero: true},
		{nombre: "esquema distinto", origin: "http://chat.example.com", host: "x", quiero: false},
		{nombre: "dominio ajeno", origin: "https://malicioso.example", host: "chat.example.com", quiero: false},
		{nombre: "subdominio no listado", origin: "https://evil.chat.example.com", host: "chat.example.com", quiero: false},
		{nombre: "origen ilegible", origin: "://", host: "chat.example.com", quiero: false},
	}

	for _, tc := range tests {
		t.Run(tc.nombre, func(t *testing.T) {
			t.Parallel()

			r := httptest.NewRequest("GET", "http://"+tc.host+"/ws", nil)
			r.Host = tc.host
			if tc.origin != "" {
				r.Header.Set("Origin", tc.origin)
			}

			if got := up.CheckOrigin(r); got != tc.quiero {
				t.Fatalf("CheckOrigin(%q) = %v, se esperaba %v", tc.origin, got, tc.quiero)
			}
		})
	}
}

func TestCheckOriginComodinAceptaTodo(t *testing.T) {
	t.Parallel()

	up := NewUpgrader([]string{AnyOrigin})
	r := httptest.NewRequest("GET", "http://localhost/ws", nil)
	r.Header.Set("Origin", "https://malicioso.example")

	if !up.CheckOrigin(r) {
		t.Fatal("con \"*\" se debe aceptar cualquier origen")
	}
}

func TestInboundValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		nombre  string
		entrada Inbound
		código  string
	}{
		{nombre: "join válido", entrada: Inbound{Type: TypeJoin, Room: "general"}},
		{nombre: "mensaje válido", entrada: Inbound{Type: TypeMessage, Room: "general", Body: "hola"}},
		{nombre: "typing válido", entrada: Inbound{Type: TypeTyping, Room: "general", Typing: Flag(false)}},
		{nombre: "directo válido", entrada: Inbound{Type: TypeDirect, To: 3, Body: "hola"}},
		{nombre: "sala inválida", entrada: Inbound{Type: TypeJoin, Room: "Sala General"}, código: CodeInvalidRoom},
		{nombre: "sala vacía", entrada: Inbound{Type: TypeLeave}, código: CodeInvalidRoom},
		{nombre: "mensaje sin cuerpo", entrada: Inbound{Type: TypeMessage, Room: "general"}, código: CodeInvalidBody},
		{nombre: "directo sin destinatario", entrada: Inbound{Type: TypeDirect, Body: "hola"}, código: CodeInvalidUser},
		{nombre: "directo sin cuerpo", entrada: Inbound{Type: TypeDirect, To: 2}, código: CodeInvalidBody},
		{nombre: "tipo desconocido", entrada: Inbound{Type: "borrar"}, código: CodeInvalidFrame},
		{nombre: "tipo solo del servidor", entrada: Inbound{Type: TypePresence}, código: CodeInvalidFrame},
	}

	for _, tc := range tests {
		t.Run(tc.nombre, func(t *testing.T) {
			t.Parallel()

			code, err := tc.entrada.Validate()
			if tc.código == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("se esperaba un error")
			}
			if code != tc.código {
				t.Fatalf("código = %q, se esperaba %q", code, tc.código)
			}
		})
	}
}

// El campo typing viaja como puntero para poder distinguir "dejó de escribir"

func TestTypingDistingueFalseDeAusente(t *testing.T) {
	t.Parallel()

	var conFalse Inbound
	if err := json.Unmarshal([]byte(`{"type":"typing","room":"general","typing":false}`), &conFalse); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if conFalse.Typing == nil || *conFalse.Typing {
		t.Fatalf("typing = %v, se esperaba false explícito", conFalse.Typing)
	}

	var sinCampo Inbound
	if err := json.Unmarshal([]byte(`{"type":"typing","room":"general"}`), &sinCampo); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if sinCampo.Typing != nil {
		t.Fatalf("typing = %v, se esperaba ausente", *sinCampo.Typing)
	}
}

func TestEncodeOmiteCamposVacios(t *testing.T) {
	t.Parallel()

	payload, err := Encode(Event{Type: TypeError, Code: CodeInternal, Message: "vaya"})
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}

	var campos map[string]any
	if err := json.Unmarshal(payload, &campos); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	for _, sobra := range []string{"room", "from", "to", "id", "sent_at", "users", "messages"} {
		if _, ok := campos[sobra]; ok {
			t.Errorf("el frame de error no debería incluir %q: %s", sobra, payload)
		}
	}
}
