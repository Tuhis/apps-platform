FROM golang:1.27-alpine AS build
WORKDIR /src
COPY . .
# -mod=mod also fetches what go.mod and go.sum don't list yet.
RUN CGO_ENABLED=0 go build -mod=mod -ldflags="-s -w" -o /out/app .

# Nothing but the program: no shell, no other files.
FROM scratch
COPY --from=build /out/app /app
USER 1000
CMD ["/app"]
