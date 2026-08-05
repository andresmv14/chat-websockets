FROM golang:1.26 AS build

WORKDIR /src

# Las dependencias se descargan en una capa aparte para que un cambio en el
# código no obligue a bajarlas otra vez.
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# CGO desactivado: el driver de SQLite es Go puro, así que el binario es
# estático y cabe en una imagen sin distribución.
RUN CGO_ENABLED=0 go build -o /out/server ./cmd/server

# El directorio de datos se crea aquí y no en tiempo de ejecución: el proceso
# corre sin privilegios y un volumen montado hereda el propietario del
# directorio que la imagen trae en esa ruta.
RUN mkdir -p /data && chown 65532:65532 /data

FROM gcr.io/distroless/static-debian12

COPY --from=build /out/server /server
COPY --from=build --chown=65532:65532 /data /data

EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/server"]
