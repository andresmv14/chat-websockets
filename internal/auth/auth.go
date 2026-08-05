// Package auth valida los access tokens que emite el servicio de

package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var (
	// ErrExpired indica que el token venció. Se distingue de ErrInvalid para

	ErrExpired = errors.New("token expirado")
	// ErrInvalid cubre firma incorrecta, algoritmo no permitido, claims

	ErrInvalid = errors.New("token inválido")
)

// Role es el rol del usuario. Se replica del proyecto 6 porque viaja dentro del

type Role string

// Roles reconocidos.
const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

// Valid indica si el rol es uno de los conocidos.
func (r Role) Valid() bool { return r == RoleUser || r == RoleAdmin }

// Claims son los claims del access token: los registrados de JWT, el rol y un

type Claims struct {
	Role     Role   `json:"role"`
	Username string `json:"name,omitempty"`
	jwt.RegisteredClaims
}

// UserID devuelve el ID de usuario guardado en el claim "sub".
func (c *Claims) UserID() (int64, error) {
	return strconv.ParseInt(c.Subject, 10, 64)
}

// Identity es la vista que el resto del servicio tiene de un usuario

type Identity struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Role     Role   `json:"-"`
}

// Manager firma y valida access tokens.
type Manager struct {
	secret    []byte
	issuer    string
	accessTTL time.Duration

	now func() time.Time
}

// NewManager crea un Manager. El secreto viene de configuración, nunca del código.
func NewManager(secret []byte, issuer string, accessTTL time.Duration) *Manager {
	return &Manager{
		secret:    secret,
		issuer:    issuer,
		accessTTL: accessTTL,
		now:       time.Now,
	}
}

// WithClock reemplaza el reloj del Manager. Solo para tests.
func (m *Manager) WithClock(now func() time.Time) *Manager {
	clone := *m
	clone.now = now
	return &clone
}

// NewAccessToken firma un access token. El servicio de chat no emite

func (m *Manager) NewAccessToken(userID int64, username string, role Role) (string, error) {
	now := m.now()

	jti, err := randomString(16)
	if err != nil {
		return "", fmt.Errorf("generando jti: %w", err)
	}

	claims := Claims{
		Role:     role,
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   strconv.FormatInt(userID, 10),
			Issuer:    m.issuer,
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(now),
			NotBefore: jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(m.accessTTL)),
		},
	}

	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(m.secret)
	if err != nil {
		return "", fmt.Errorf("firmando token: %w", err)
	}

	return signed, nil
}

// Parse valida firma, algoritmo, emisor y vigencia, y devuelve la identidad.
func (m *Manager) Parse(raw string) (Identity, error) {
	claims := &Claims{}

	_, err := jwt.ParseWithClaims(raw, claims,
		func(t *jwt.Token) (any, error) { return m.secret, nil },

		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(m.issuer),
		jwt.WithExpirationRequired(),
		jwt.WithTimeFunc(m.now),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return Identity{}, ErrExpired
		}
		return Identity{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}

	if !claims.Role.Valid() {
		return Identity{}, fmt.Errorf("%w: rol desconocido", ErrInvalid)
	}

	userID, err := claims.UserID()
	if err != nil {
		return Identity{}, fmt.Errorf("%w: subject no numérico", ErrInvalid)
	}

	username := claims.Username
	if username == "" {
		username = "usuario-" + claims.Subject
	}

	return Identity{ID: userID, Username: username, Role: claims.Role}, nil
}

func randomString(nBytes int) (string, error) {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}
