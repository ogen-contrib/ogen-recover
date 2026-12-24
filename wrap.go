package ogenrecover

import (
	"context"
	"net/http"
)

// Wrap wraps an ogen-generated *Server (or any [Router]) in an HTTP panic
// recovery middleware that lazily resolves OpenAPI route metadata via FindPath
// only when a panic occurs. It is equivalent to calling [WrapHandler] with
// [WithFinder](server) prepended to opts.
func Wrap[R Route](server Router[R], opts ...Option) http.Handler {
	allOpts := make([]Option, 0, len(opts)+1)
	allOpts = append(allOpts, WithFinder(server))
	allOpts = append(allOpts, opts...)
	return WrapHandler(server, allOpts...)
}

// WrapHandler wraps an [http.Handler] in a panic recovery middleware. Pair
// with [WithFinder] when mounting around middleware chains wrapping an ogen
// *Server, or use without [WithFinder] for standalone handlers such as
// WebhookServer.Handler(name), OpenAPI docs, or health checks.
func WrapHandler(next http.Handler, opts ...Option) http.Handler {
	cfg := newConfig(opts...)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rw := &responseWriter{ResponseWriter: w}
		st := newRequestState(cfg)
		r = r.WithContext(context.WithValue(r.Context(), stateKeyType{}, st))

		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}
			if isAbortHandler(recovered) {
				panic(recovered)
			}

			var route RouteInfo
			if cfg.finder != nil {
				route = cfg.finder(r)
			}
			route = mergeRouteInfo(route, st.getRoute())

			p := newPanic(recovered, route, cfg.withStack)

			if !st.consumeRePanicked() {
				cfg.runOnPanic(r.Context(), r, p)
			}

			if cfg.rePanic {
				panic(recovered)
			}

			if !rw.wroteHeader {
				cfg.writeError(rw, r, p)
			}
		}()

		next.ServeHTTP(rw, r)
	})
}
