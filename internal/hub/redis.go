package hub

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisBus propaga los eventos del chat entre instancias con pub/sub.

type RedisBus struct {
	client  *redis.Client
	channel string
}

// NewRedisBus conecta con Redis y verifica el enlace antes de devolverlo: es

func NewRedisBus(ctx context.Context, addr, password string, db int, channel string) (*RedisBus, error) {
	client := redis.NewClient(&redis.Options{
		Addr:     addr,
		Password: password,
		DB:       db,
	})

	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	if err := client.Ping(pingCtx).Err(); err != nil {
		client.Close()
		return nil, fmt.Errorf("conectando con redis en %s: %w", addr, err)
	}

	return &RedisBus{client: client, channel: channel}, nil
}

// Publish envía el evento al canal compartido.
func (b *RedisBus) Publish(ctx context.Context, payload []byte) error {
	if err := b.client.Publish(ctx, b.channel, payload).Err(); err != nil {
		return fmt.Errorf("publicando en %s: %w", b.channel, err)
	}
	return nil
}

// Subscribe abre la suscripción y devuelve los payloads recibidos. go-redis

func (b *RedisBus) Subscribe(ctx context.Context) (<-chan []byte, error) {
	sub := b.client.Subscribe(ctx, b.channel)
	if _, err := sub.Receive(ctx); err != nil {
		sub.Close()
		return nil, fmt.Errorf("suscribiéndose a %s: %w", b.channel, err)
	}

	out := make(chan []byte, 256)
	go func() {
		defer close(out)
		defer sub.Close()

		for msg := range sub.Channel() {
			select {
			case out <- []byte(msg.Payload):
			case <-ctx.Done():
				return
			}
		}
	}()

	return out, nil
}

// Close cierra la conexión con Redis.
func (b *RedisBus) Close() error { return b.client.Close() }
