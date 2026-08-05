package server

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	"chat-ws/internal/auth"
)

type ctxKey int

const ctxKeyIdentity ctxKey = iota

// IdentityFrom devuelve el usuario que puso el middleware de autenticación.
func IdentityFrom(ctx context.Context) (auth.Identity, bool) {
	id, ok := ctx.Value(ctxKeyIdentity).(auth.Identity)
	return id, ok
}

type middleware func(http.Handler) http.Handler

func chain(h http.Handler, mws ...middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

func authenticate(tm *auth.Manager, allowQuery bool) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, ok := bearerToken(r)
			if !ok && allowQuery {
				raw = strings.TrimSpace(r.URL.Query().Get("token"))
				ok = raw != ""
			}
			if !ok {
				w.Header().Set("WWW-Authenticate", `Bearer realm="chat"`)
				writeError(w, http.StatusUnauthorized, "missing_token",
					"falta el access token")
				return
			}

			identity, err := tm.Parse(raw)
			if err != nil {
				switch {
				case errors.Is(err, auth.ErrExpired):
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="token expirado"`)
					writeError(w, http.StatusUnauthorized, "token_expired", "el access token expiró")
				default:
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					writeError(w, http.StatusUnauthorized, "invalid_token", "token inválido")
				}
				return
			}

			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKeyIdentity, identity)))
		})
	}
}

func recoverPanic(logger *slog.Logger) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("panic en handler", "metodo", r.Method, "ruta", r.URL.Path, "panic", rec)
					writeError(w, http.StatusInternalServerError, "internal_error", "error interno")
				}
			}()

			next.ServeHTTP(w, r)
		})
	}
}

func logRequests(logger *slog.Logger) middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

			next.ServeHTTP(rec, r)

			logger.Info("peticion",
				"metodo", r.Method,
				"ruta", r.URL.Path,
				"estado", rec.status,
				"duracion", time.Since(start).Round(time.Millisecond).String())
		})
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	r.status = http.StatusSwitchingProtocols
	return http.NewResponseController(r.ResponseWriter).Hijack()
}

func bearerToken(r *http.Request) (string, bool) {
	header := r.Header.Get("Authorization")
	if header == "" {
		return "", false
	}

	scheme, value, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}

	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}

	return value, true
}
