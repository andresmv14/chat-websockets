package ws

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// AnyOrigin desactiva la lista blanca. Solo tiene sentido en desarrollo: un

const AnyOrigin = "*"

// NewUpgrader construye el upgrader con una comprobación de origen real.

func NewUpgrader(allowedOrigins []string) *websocket.Upgrader {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	any := false
	for _, o := range allowedOrigins {
		o = strings.ToLower(strings.TrimSpace(strings.TrimSuffix(o, "/")))
		if o == "" {
			continue
		}
		if o == AnyOrigin {
			any = true
			continue
		}
		allowed[o] = struct{}{}
	}

	return &websocket.Upgrader{
		HandshakeTimeout: 10 * time.Second,
		ReadBufferSize:   1024,
		WriteBufferSize:  1024,
		CheckOrigin: func(r *http.Request) bool {
			origin := r.Header.Get("Origin")
			if origin == "" {
				return true
			}
			if any {
				return true
			}

			u, err := url.Parse(origin)
			if err != nil || u.Host == "" {
				return false
			}

			normalized := strings.ToLower(u.Scheme + "://" + u.Host)
			if _, ok := allowed[normalized]; ok {
				return true
			}

			return strings.EqualFold(u.Host, r.Host)
		},
	}
}
