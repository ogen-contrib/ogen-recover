# ogen-recover

[![CI](https://github.com/ogen-contrib/ogen-recover/actions/workflows/ci.yml/badge.svg)](https://github.com/ogen-contrib/ogen-recover/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/ogen-contrib/ogen-recover?include_prereleases)](https://github.com/ogen-contrib/ogen-recover/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/ogen-contrib/ogen-recover.svg)](https://pkg.go.dev/github.com/ogen-contrib/ogen-recover)
[![License](https://img.shields.io/github/license/ogen-contrib/ogen-recover)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](https://go.dev)
[![ogen](https://img.shields.io/badge/ogen-v1-blue)](https://github.com/ogen-go/ogen)

`ogenrecover` is a focused, [ogen](https://github.com/ogen-go/ogen)-native panic recovery middleware with zero runtime dependencies outside `github.com/ogen-go/ogen` and the Go standard library.

## Features

- **Two coordinated recovery boundaries:**
  - `Wrap` / `WrapHandler` guards the outer `net/http.Handler` boundary (routing, parameter/body decoding, `Handler.NewError`, and response encoding) with **lazy `FindPath` route resolution**—zero routing overhead on normal requests.
  - `Middleware` guards generated ogen operation handlers, converting handler panics into typed `*PanicError` values so `Handler.NewError` can format native OpenAPI error responses without triggering duplicate outer recovery.
- **Privacy-safe by default:** Never leaks raw panic values or stack traces in default HTTP `500 Internal Server Error` responses or `PanicError.Error()` (`"panic (<type>)"`).
- **Composable observability hooks:** Repeatable `WithOnPanic` callbacks integrate cleanly with [`ogen-slog`](https://github.com/ogen-contrib/ogen-slog) and [`ogen-otel`](https://github.com/ogen-contrib/ogen-otel) with zero dependency on either library.
- **Correct HTTP semantics:** Always re-panics `http.ErrAbortHandler` untouched, tracks only final non-1xx `WriteHeader` / `Write` calls (so `100 Continue` / `103 Early Hints` do not suppress 500 error writing), and implements `Unwrap() http.ResponseWriter` for full `http.ResponseController` compatibility.

## Installation

```bash
go get github.com/ogen-contrib/ogen-recover
```

## Usage

### Basic HTTP Recovery

Zero-arg `ogenrecover.Wrap(server)` works out of the box with safe `500 Internal Server Error` responses and lazy `FindPath` route resolution:

```go
httpHandler := ogenrecover.Wrap(server)
```

For non-`FindPath` handlers such as `WebhookServer.Handler(name)`, OpenAPI documentation endpoints, or health probes, use `ogenrecover.WrapHandler(next, opts...)`.

### Composing with `ogen-slog`, `ogen-otel`, and RFC 9457

```go
handler := ogenrecover.WrapHandler(
    server,
    ogenrecover.WithFinder(server),
    ogenrecover.WithOnPanic(func(ctx context.Context, _ *http.Request, p ogenrecover.Panic) {
        ogenslog.RecordPanic(ctx, p.Value, p.Stack)
        ogenotel.RecordPanic(ctx, p.Value, p.Stack)
    }),
    ogenrecover.WithErrorHandler(writeRFC9457Problem),
)
```

### Converting Handler Panics into `*PanicError` for `Handler.NewError`

Mount `ogenrecover.Middleware()` inside `NewServer` to handle operation handler panics natively inside `Handler.NewError`:

```go
server, err := petstore.NewServer(
    handler,
    petstore.WithMiddleware(ogenrecover.Middleware()),
)
if err != nil {
    panic(err)
}

httpHandler := ogenrecover.Wrap(
    server,
    ogenrecover.WithOnPanic(func(ctx context.Context, _ *http.Request, p ogenrecover.Panic) {
        ogenslog.RecordPanic(ctx, p.Value, p.Stack)
        ogenotel.RecordPanic(ctx, p.Value, p.Stack)
    }),
)
```

Inside `Handler.NewError(ctx, err)`:

```go
if pe, ok := ogenrecover.AsPanicError(err); ok {
    // pe.Error() returns safe "panic (<type>)"; pe.Route has matched OpenAPI metadata.
    return newInternalProblem(ctx, pe)
}
```

## Options Reference

| Option | Description | Default |
| --- | --- | --- |
| `WithFinder(finder)` | Lazily resolves `RouteInfo` via `FindPath` on panic | `server` in `Wrap`; unset in `WrapHandler` |
| `WithOnPanic(fn)` | Repeatable hook invoked in registration order on panic (even after headers are written) | None |
| `WithErrorHandler(fn)` | Custom HTTP responder called by `Wrap` / `WrapHandler` when headers have not yet been written | Safe `500 Internal Server Error` via `http.Error` |
| `WithStack(enabled)` | Captures `debug.Stack()` into `Panic.Stack` | `true` |
| `WithRePanic(enabled)` | Runs `WithOnPanic` hooks and re-panics without writing a response | `false` |

## Development

### Nix

```bash
nix develop
make lint
make test
```

### Run tests

```bash
go tool ginkgo run -v -r --race -coverprofile=coverage.out -covermode=atomic ./...
```

## License

[MIT](LICENSE)
