# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS builder
WORKDIR /src

COPY go.mod ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/commonplace ./cmd/commonplace

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /out/commonplace /commonplace

EXPOSE 8080
ENTRYPOINT ["/commonplace"]
# Defaults to Cloud Run Job execution; override CMD to ["serve"] for HTTP server mode.
CMD ["job"]
