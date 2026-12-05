FROM docker.io/library/golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /staan2tavily .

# static: no libc, but CA certificates and tzdata; nonroot: UID 65532
FROM gcr.io/distroless/static:nonroot
COPY --from=build /staan2tavily /staan2tavily
EXPOSE 8080
USER nonroot:nonroot
ENTRYPOINT ["/staan2tavily"]
