package ogenrecover

import (
	"context"

	"github.com/ogen-go/ogen/middleware"
)

// Middleware returns an ogen [middleware.Middleware] that recovers panics
// inside generated operation handlers, invokes configured [WithOnPanic] hooks
// with [RouteInfo] populated from [middleware.Request], and converts the panic
// into a [*PanicError] so Handler.NewError can format a typed OpenAPI error
// response.
//
// When mounted inside [Wrap] or [WrapHandler], Middleware inherits outer
// options (with any local opts applied on top), avoids duplicate recovery, and
// backfills operation metadata for non-FindPath handlers such as webhooks.
func Middleware(opts ...Option) middleware.Middleware {
	standaloneCfg := newConfig(opts...)

	return func(req middleware.Request, next middleware.Next) (resp middleware.Response, err error) {
		st := stateFromContext(req.Context)
		effCfg := standaloneCfg
		if st != nil {
			effCfg = st.cfg
			if len(opts) > 0 {
				effCfg = st.cfg.clone()
				effCfg.apply(opts...)
			}
		}

		reqRoute := RouteInfo{
			Name:        req.OperationName,
			OperationID: req.OperationID,
			Summary:     req.OperationSummary,
			Matched:     req.OperationName != "" || req.OperationID != "",
		}
		if st != nil && reqRoute.Matched {
			st.setRoute(reqRoute)
		}

		defer func() {
			recovered := recover()
			if recovered == nil {
				return
			}
			if isAbortHandler(recovered) {
				panic(recovered)
			}

			route := reqRoute
			if effCfg.finder != nil && req.Raw != nil {
				route = mergeRouteInfo(route, effCfg.finder(req.Raw))
			}

			ctx := req.Context
			if ctx == nil && req.Raw != nil {
				ctx = req.Raw.Context()
			}
			if ctx == nil {
				ctx = context.Background()
			}

			p := newPanic(recovered, route, effCfg.withStack)
			effCfg.runOnPanic(ctx, req.Raw, p)

			if effCfg.rePanic {
				if st != nil {
					st.markRePanicked()
				}
				panic(recovered)
			}

			resp = middleware.Response{}
			err = &PanicError{Panic: p}
		}()

		return next(req)
	}
}
