// Command loadtest abre miles de conexiones WebSocket contra el servidor de

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"

	"chat-ws/internal/auth"
	"chat-ws/internal/room"
	"chat-ws/internal/ws"
)

type options struct {
	wsURL    string
	apiURL   string
	secret   string
	issuer   string
	conns    int
	rooms    int
	duration time.Duration
	interval time.Duration
	dialRate int
}

func main() {
	var opt options
	flag.StringVar(&opt.wsURL, "url", "ws://localhost:8080/ws", "endpoint WebSocket")
	flag.StringVar(&opt.apiURL, "api", "", "base de la API HTTP (por defecto se deduce de -url)")
	flag.StringVar(&opt.secret, "secret", os.Getenv("JWT_SECRET"), "secreto HS256 para firmar los tokens de prueba")
	flag.StringVar(&opt.issuer, "issuer", envOr("JWT_ISSUER", "auth-jwt"), "emisor esperado por el servidor")
	flag.IntVar(&opt.conns, "conns", 1000, "conexiones simultáneas")
	flag.IntVar(&opt.rooms, "rooms", 20, "salas entre las que repartir las conexiones")
	flag.DurationVar(&opt.duration, "duration", 30*time.Second, "duración de la prueba")
	flag.DurationVar(&opt.interval, "interval", 5*time.Second, "intervalo de envío por conexión")
	flag.IntVar(&opt.dialRate, "dial-rate", 200, "conexiones nuevas por segundo durante la rampa")
	flag.Parse()

	if err := run(opt); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(opt options) error {
	if len(opt.secret) < 32 {
		return errors.New("hace falta -secret (o JWT_SECRET) con al menos 32 caracteres")
	}
	if opt.conns < 1 || opt.rooms < 1 {
		return errors.New("-conns y -rooms deben ser >= 1")
	}
	if opt.apiURL == "" {
		derived, err := deriveAPIURL(opt.wsURL)
		if err != nil {
			return err
		}
		opt.apiURL = derived
	}

	tokens := auth.NewManager([]byte(opt.secret), opt.issuer, time.Hour)

	adminToken, err := tokens.NewAccessToken(1, "loadtest", auth.RoleAdmin)
	if err != nil {
		return fmt.Errorf("firmando token de administración: %w", err)
	}

	roomIDs := make([]string, opt.rooms)
	for i := range roomIDs {
		name := fmt.Sprintf("carga %d", i)
		id, err := createRoom(opt.apiURL, adminToken, name)
		if err != nil {
			return err
		}
		roomIDs[i] = id
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, opt.duration)
	defer cancel()

	fmt.Printf("abriendo %d conexiones sobre %d salas contra %s\n", opt.conns, opt.rooms, opt.wsURL)

	results := make([]result, opt.conns)
	var wg sync.WaitGroup

	gap := time.Second / time.Duration(max(opt.dialRate, 1))
	start := time.Now()

rampa:
	for i := range opt.conns {
		select {
		case <-ctx.Done():

			results = results[:i]
			break rampa
		case <-time.After(gap):
		}

		wg.Add(1)
		go func(idx int) {
			defer wg.Done()

			results[idx] = runClient(ctx, opt, tokens, int64(idx+2), roomIDs[idx%len(roomIDs)])
		}(i)
	}

	wg.Wait()
	report(results, time.Since(start))
	return nil
}

type result struct {
	dial      time.Duration
	connected bool
	sent      int
	received  int
	latencies []time.Duration
	err       error
}

func runClient(ctx context.Context, opt options, tokens *auth.Manager, userID int64, roomID string) result {
	var res result

	token, err := tokens.NewAccessToken(userID, fmt.Sprintf("carga-%d", userID), auth.RoleUser)
	if err != nil {
		res.err = err
		return res
	}

	dialer := websocket.Dialer{HandshakeTimeout: 15 * time.Second}
	target := opt.wsURL + "?token=" + url.QueryEscape(token)

	dialStart := time.Now()
	conn, resp, err := dialer.DialContext(ctx, target, nil)
	if err != nil {
		if resp != nil {
			resp.Body.Close()
			res.err = fmt.Errorf("handshake: %w (http %d)", err, resp.StatusCode)
		} else {
			res.err = fmt.Errorf("handshake: %w", err)
		}
		return res
	}
	defer conn.Close()
	resp.Body.Close()

	res.dial = time.Since(dialStart)
	res.connected = true

	if err := conn.WriteJSON(ws.Inbound{Type: ws.TypeJoin, Room: roomID}); err != nil {
		res.err = fmt.Errorf("join: %w", err)
		return res
	}

	readerDone := make(chan []time.Duration, 1)
	go func() {
		var latencies []time.Duration
		defer func() { readerDone <- latencies }()

		for {
			var ev ws.Event
			if err := conn.ReadJSON(&ev); err != nil {
				return
			}
			if ev.Type != ws.TypeMessage || ev.From == nil || ev.From.ID != userID {
				continue
			}
			sentAt, err := strconv.ParseInt(ev.Body, 10, 64)
			if err != nil {
				continue
			}
			latencies = append(latencies, time.Since(time.Unix(0, sentAt)))
		}
	}()

	res.sent = writeLoop(ctx, conn, opt.interval, roomID)

	deadline := time.Now().Add(2 * time.Second)
	closeFrame := websocket.FormatCloseMessage(websocket.CloseNormalClosure, "")
	if err := conn.WriteControl(websocket.CloseMessage, closeFrame, deadline); err != nil {
		conn.Close()
	}

	select {
	case res.latencies = <-readerDone:
	case <-time.After(2 * time.Second):

		conn.Close()
		res.latencies = <-readerDone
	}
	res.received = len(res.latencies)

	return res
}

func writeLoop(ctx context.Context, conn *websocket.Conn, interval time.Duration, roomID string) int {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	sent := 0
	for {
		select {
		case <-ctx.Done():
			return sent
		case <-ticker.C:
			body := strconv.FormatInt(time.Now().UnixNano(), 10)
			if err := conn.WriteJSON(ws.Inbound{Type: ws.TypeMessage, Room: roomID, Body: body}); err != nil {
				return sent
			}
			sent++
		}
	}
}

func report(results []result, elapsed time.Duration) {
	var (
		connected int
		sent      int
		received  int
		dials     []time.Duration
		all       []time.Duration
		failures  = map[string]int{}
	)

	for _, r := range results {
		if r.err != nil {
			failures[r.err.Error()]++
		}
		if !r.connected {
			continue
		}
		connected++
		sent += r.sent
		received += r.received
		dials = append(dials, r.dial)
		all = append(all, r.latencies...)
	}

	fmt.Printf("\nduración          %s\n", elapsed.Round(time.Millisecond))
	fmt.Printf("conexiones        %d de %d\n", connected, len(results))
	fmt.Printf("mensajes enviados %d\n", sent)
	fmt.Printf("ecos recibidos    %d\n", received)

	printLatencies("handshake", dials)
	printLatencies("mensaje (ida y vuelta)", all)

	if len(failures) > 0 {
		fmt.Println("\nfallos:")
		for msg, n := range failures {
			fmt.Printf("  %4d  %s\n", n, msg)
		}
	}
}

func printLatencies(label string, values []time.Duration) {
	if len(values) == 0 {
		fmt.Printf("\n%s: sin muestras\n", label)
		return
	}

	sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
	fmt.Printf("\n%s (%d muestras)\n", label, len(values))
	for _, p := range []float64{50, 90, 99} {
		fmt.Printf("  p%-3.0f %s\n", p, percentile(values, p).Round(time.Microsecond))
	}
	fmt.Printf("  max  %s\n", values[len(values)-1].Round(time.Microsecond))
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	idx := int(p / 100 * float64(len(sorted)))
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}

func createRoom(apiURL, token, name string) (string, error) {
	body, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		return "", err
	}

	req, err := http.NewRequest(http.MethodPost, strings.TrimSuffix(apiURL, "/")+"/rooms", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("creando sala %q: %w", name, err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusCreated:
		var created struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
			return "", fmt.Errorf("respuesta de creación ilegible: %w", err)
		}
		return created.ID, nil
	case http.StatusConflict:

		return room.SlugID(name)
	default:
		payload, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("creando sala %q: http %d: %s", name, resp.StatusCode, payload)
	}
}

func deriveAPIURL(wsURL string) (string, error) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return "", fmt.Errorf("URL inválida %q: %w", wsURL, err)
	}

	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	default:
		return "", fmt.Errorf("esquema %q inesperado, se esperaba ws o wss", u.Scheme)
	}

	u.Path = ""
	u.RawQuery = ""
	return u.String(), nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
