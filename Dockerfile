FROM golang:1.26-alpine AS build
RUN apk add --no-cache git
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM debian:trixie-slim AS ipxe
RUN apt-get update && apt-get install -y --no-install-recommends ipxe

FROM gcr.io/distroless/static-debian13
COPY --from=build /out/ /usr/local/bin/
COPY --from=ipxe /usr/lib/ipxe/ipxe.efi /usr/share/wirehaven/ipxe.efi
ENV WIREHAVEN_IPXE_EFI=/usr/share/wirehaven/ipxe.efi \
    WIREHAVEN_DATA_DIR=/var/lib/wirehaven
ENTRYPOINT ["/usr/local/bin/wirehaven"]
