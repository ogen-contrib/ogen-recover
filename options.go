package ogenrecover

import (
	"context"
	"net/http"
	"slices"
)

// Option configures [Wrap], [WrapHandler], and [Middleware].
type Option func(*config)

type config struct {
	finder       func(r *http.Request) RouteInfo
	onPanic      []func(ctx context.Context, r *http.Request, p Panic)
	errorHandler func(w http.ResponseWriter, r *http.Request, p Panic)
	withStack    bool
	rePanic      bool
}

func newConfig(opts ...Option) *config {
	cfg := &config{
		withStack: true,
	}
	cfg.apply(opts...)
	return cfg
}

func (c *config) apply(opts ...Option) {
	for _, opt := range opts {
		if opt != nil {
			opt(c)
		}
	}
}

func (c *config) clone() *config {
	cp := *c
	cp.onPanic = slices.Clone(c.onPanic)
	return &cp
}

func (c *config) runOnPanic(ctx context.Context, r *http.Request, p Panic) {
	for _, fn := range c.onPanic {
		fn(ctx, r, p)
	}
}

func (c *config) writeError(w http.ResponseWriter, r *http.Request, p Panic) {
	if c.errorHandler != nil {
		c.errorHandler(w, r, p)
		return
	}
	defaultErrorHandler(w, r, p)
}

func defaultErrorHandler(w http.ResponseWriter, _ *http.Request, _ Panic) {
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}

// WithFinder configures an ogen route [Finder] (such as a generated *Server)
// for lazy route resolution when a panic occurs.
func WithFinder[R Route](finder Finder[R]) Option {
	if finder == nil {
		return nil
	}
	return func(c *config) {
		c.finder = func(r *http.Request) RouteInfo {
			if r == nil || r.URL == nil {
				return RouteInfo{}
			}
			matched, ok := finder.FindPath(r.Method, r.URL)
			if !ok {
				return RouteInfo{}
			}
			return extractRouteInfo(matched)
		}
	}
}

// WithOnPanic registers a hook invoked when a panic is recovered. It may be
// called multiple times; hooks run in registration order even when HTTP
// headers have already been written.
func WithOnPanic(fn func(ctx context.Context, r *http.Request, p Panic)) Option {
	if fn == nil {
		return nil
	}
	return func(c *config) {
		c.onPanic = append(c.onPanic, fn)
	}
}

// WithErrorHandler overrides the HTTP error response written by [Wrap] and
// [WrapHandler] when a panic occurs before final response headers have been
// written. Passing nil restores the default 500 Internal Server Error handler.
func WithErrorHandler(fn func(w http.ResponseWriter, r *http.Request, p Panic)) Option {
	return func(c *config) {
		c.errorHandler = fn
	}
}

// WithStack controls whether [runtime/debug.Stack] is captured into
// [Panic.Stack] when a panic is recovered (enabled by default).
func WithStack(enabled bool) Option {
	return func(c *config) {
		c.withStack = enabled
	}
}

// WithRePanic controls whether the recovered panic value is re-panicked after
// running [WithOnPanic] hooks without writing an HTTP response (disabled by
// default).
func WithRePanic(enabled bool) Option {
	return func(c *config) {
		c.rePanic = enabled
	}
}
