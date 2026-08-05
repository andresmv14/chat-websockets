package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const testSecret = "secreto-de-pruebas-con-mas-de-32-caracteres"

func newTestManager() *Manager {
	return NewManager([]byte(testSecret), "auth-jwt", 15*time.Minute)
}

func TestParseAceptaTokenPropio(t *testing.T) {
	t.Parallel()

	m := newTestManager()
	raw, err := m.NewAccessToken(42, "ana", RoleAdmin)
	if err != nil {
		t.Fatalf("NewAccessToken: %v", err)
	}

	identity, err := m.Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if identity.ID != 42 || identity.Username != "ana" || identity.Role != RoleAdmin {
		t.Fatalf("identidad = %+v", identity)
	}
}

// Los tokens del proyecto 6 no llevan el claim "name": el chat tiene que

func TestParseInventaNombreCuandoElTokenNoLoTrae(t *testing.T) {
	t.Parallel()

	m := newTestManager()
	raw, err := m.NewAccessToken(7, "", RoleUser)
	if err != nil {
		t.Fatalf("NewAccessToken: %v", err)
	}

	identity, err := m.Parse(raw)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if identity.Username != "usuario-7" {
		t.Fatalf("username = %q", identity.Username)
	}
}

func TestParseRechazaTokensInvalidos(t *testing.T) {
	t.Parallel()

	m := newTestManager()

	firmar := func(t *testing.T, claims jwt.Claims, method jwt.SigningMethod, key any) string {
		t.Helper()
		raw, err := jwt.NewWithClaims(method, claims).SignedString(key)
		if err != nil {
			t.Fatalf("firmando: %v", err)
		}
		return raw
	}

	base := func() Claims {
		now := time.Now()
		return Claims{
			Role: RoleUser,
			RegisteredClaims: jwt.RegisteredClaims{
				Subject:   "1",
				Issuer:    "auth-jwt",
				IssuedAt:  jwt.NewNumericDate(now),
				ExpiresAt: jwt.NewNumericDate(now.Add(time.Hour)),
			},
		}
	}

	tests := []struct {
		nombre string
		token  func(t *testing.T) string
		quiero error
	}{
		{
			nombre: "firma con otro secreto",
			token: func(t *testing.T) string {
				return firmar(t, base(), jwt.SigningMethodHS256, []byte("otro-secreto-igual-de-largo-para-hs256"))
			},
			quiero: ErrInvalid,
		},
		{
			nombre: "algoritmo none",
			token: func(t *testing.T) string {
				return firmar(t, base(), jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType)
			},
			quiero: ErrInvalid,
		},
		{
			nombre: "emisor distinto",
			token: func(t *testing.T) string {
				c := base()
				c.Issuer = "otro-servicio"
				return firmar(t, c, jwt.SigningMethodHS256, []byte(testSecret))
			},
			quiero: ErrInvalid,
		},
		{
			nombre: "rol desconocido",
			token: func(t *testing.T) string {
				c := base()
				c.Role = "superadmin"
				return firmar(t, c, jwt.SigningMethodHS256, []byte(testSecret))
			},
			quiero: ErrInvalid,
		},
		{
			nombre: "subject no numérico",
			token: func(t *testing.T) string {
				c := base()
				c.Subject = "ana@example.com"
				return firmar(t, c, jwt.SigningMethodHS256, []byte(testSecret))
			},
			quiero: ErrInvalid,
		},
		{
			nombre: "sin expiración",
			token: func(t *testing.T) string {
				c := base()
				c.ExpiresAt = nil
				return firmar(t, c, jwt.SigningMethodHS256, []byte(testSecret))
			},
			quiero: ErrInvalid,
		},
		{
			nombre: "expirado",
			token: func(t *testing.T) string {
				c := base()
				c.ExpiresAt = jwt.NewNumericDate(time.Now().Add(-time.Minute))
				return firmar(t, c, jwt.SigningMethodHS256, []byte(testSecret))
			},
			quiero: ErrExpired,
		},
		{
			nombre: "basura",
			token:  func(*testing.T) string { return "no-es-un-jwt" },
			quiero: ErrInvalid,
		},
	}

	for _, tc := range tests {
		t.Run(tc.nombre, func(t *testing.T) {
			t.Parallel()

			if _, err := m.Parse(tc.token(t)); !errors.Is(err, tc.quiero) {
				t.Fatalf("error = %v, se esperaba %v", err, tc.quiero)
			}
		})
	}
}

func TestParseUsaElRelojInyectado(t *testing.T) {
	t.Parallel()

	m := newTestManager()
	raw, err := m.NewAccessToken(1, "ana", RoleUser)
	if err != nil {
		t.Fatalf("NewAccessToken: %v", err)
	}

	futuro := m.WithClock(func() time.Time { return time.Now().Add(time.Hour) })
	if _, err := futuro.Parse(raw); !errors.Is(err, ErrExpired) {
		t.Fatalf("error = %v, se esperaba %v", err, ErrExpired)
	}

	if _, err := m.Parse(raw); err != nil {
		t.Fatalf("Parse en el manager original: %v", err)
	}
}
