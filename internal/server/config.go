package server

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const secretMinLen = 32

// Config agrupa los parámetros ajustables del servicio.
type Config struct {
	Port string

	DatabaseDSN string

	JWTSecret []byte
	JWTIssuer string

	AccessTTL time.Duration

	AllowedOrigins []string

	RedisAddr     string
	RedisPassword string
	RedisDB       int
	RedisChannel  string

	InstanceID string

	SendBuffer int

	ShutdownTimeout time.Duration
}

// Load lee la configuración del entorno y valida lo que no puede tener un valor

func Load() (Config, error) {
	secret := os.Getenv("JWT_SECRET")
	if len(secret) < secretMinLen {
		return Config{}, fmt.Errorf(
			"JWT_SECRET debe tener al menos %d caracteres (actual: %d); genera uno con: openssl rand -base64 48",
			secretMinLen, len(secret))
	}

	origins := parseList(getEnv("ALLOWED_ORIGINS", "http://localhost:8080"))
	if len(origins) == 0 {
		return Config{}, errors.New("ALLOWED_ORIGINS no puede quedar vacío")
	}

	buffer := getEnvInt("SEND_BUFFER", 64)
	if buffer < 1 {
		return Config{}, errors.New("SEND_BUFFER debe ser >= 1")
	}

	cfg := Config{
		Port:            getEnv("PORT", "8080"),
		DatabaseDSN:     getEnv("DATABASE_DSN", "chat.db"),
		JWTSecret:       []byte(secret),
		JWTIssuer:       getEnv("JWT_ISSUER", "auth-jwt"),
		AccessTTL:       getEnvDuration("ACCESS_TTL", 15*time.Minute),
		AllowedOrigins:  origins,
		RedisAddr:       getEnv("REDIS_ADDR", ""),
		RedisPassword:   os.Getenv("REDIS_PASSWORD"),
		RedisDB:         getEnvInt("REDIS_DB", 0),
		RedisChannel:    getEnv("REDIS_CHANNEL", "chat:events"),
		InstanceID:      getEnv("INSTANCE_ID", ""),
		SendBuffer:      buffer,
		ShutdownTimeout: getEnvDuration("SHUTDOWN_TIMEOUT", 10*time.Second),
	}

	return cfg, nil
}

// LogValue evita que el secreto acabe en los logs si alguien registra la

func (c Config) LogValue() slog.Value {
	redis := c.RedisAddr
	if redis == "" {
		redis = "(instancia única)"
	}
	return slog.GroupValue(
		slog.String("port", c.Port),
		slog.String("db", c.DatabaseDSN),
		slog.String("issuer", c.JWTIssuer),
		slog.String("redis", redis),
		slog.String("origins", strings.Join(c.AllowedOrigins, ",")),
		slog.Int("send_buffer", c.SendBuffer),
	)
}

func parseList(raw string) []string {
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func getEnv(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func getEnvInt(key string, def int) int {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return def
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		slog.Warn("valor de configuración inválido", "clave", key, "usando", def)
		return def
	}
	return n
}

func getEnvDuration(key string, def time.Duration) time.Duration {
	raw, ok := os.LookupEnv(key)
	if !ok || raw == "" {
		return def
	}
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if secs, err := strconv.Atoi(raw); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}

	slog.Warn("duración de configuración inválida", "clave", key, "usando", def)
	return def
}
