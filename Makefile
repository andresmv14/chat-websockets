.PHONY: build test lint run loadtest up down clean

BIN := bin/server

build:
	go build -o $(BIN) ./cmd/server
	go build -o bin/loadtest ./cmd/loadtest

test:
	go test -race ./...

lint:
	gofmt -l .
	go vet ./...

run:
	go run ./cmd/server

# El -race es lo que hace útil la prueba: 1000 conexiones y ningún aviso del
# detector de carreras.
loadtest:
	go run -race ./cmd/loadtest -conns 1000 -duration 30s

up:
	docker compose up -d --build

down:
	docker compose down -v

clean:
	rm -rf bin coverage.out
