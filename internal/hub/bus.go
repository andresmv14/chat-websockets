package hub

import "context"

// nopBus es el bus de una sola instancia: publicar no hace nada y no hay nada
// a lo que suscribirse. Permite que el servidor arranque sin Redis sin llenar
// el hub de comprobaciones de nil.
type nopBus struct{}

func (nopBus) Publish(context.Context, []byte) error { return nil }

// Subscribe devuelve un channel nil: el suscriptor lo detecta y termina en vez
// de quedarse esperando eventos que nunca llegarán.
func (nopBus) Subscribe(context.Context) (<-chan []byte, error) { return nil, nil }

func (nopBus) Close() error { return nil }
