package ogenrecover

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"sync"
)

// Route describes an ogen-generated OpenAPI route returned by FindPath.
// Optional methods (OperationGroup() string and Summary() string) are detected
// automatically via type assertions without reflection.
type Route interface {
	Name() string
	OperationID() string
	PathPattern() string
}

// Finder resolves an HTTP method and URL against ogen-generated OpenAPI routes.
type Finder[R Route] interface {
	FindPath(method string, u *url.URL) (R, bool)
}

// Router matches every ogen-generated *Server without reflection.
type Router[R Route] interface {
	http.Handler
	Finder[R]
}

// RouteInfo holds resolved OpenAPI operation metadata for a panicked request.
// Matched is false when the request did not match an ogen route.
type RouteInfo struct {
	Name           string
	OperationID    string
	OperationGroup string
	Summary        string
	PathPattern    string
	Matched        bool
}

// Panic describes a recovered panic and the OpenAPI route where it occurred.
type Panic struct {
	Value any
	Stack []byte
	Type  string
	Route RouteInfo
}

// PanicError wraps a recovered handler [Panic] as an error returned by
// [Middleware] so ogen's Handler.NewError can format a typed OpenAPI error
// response.
type PanicError struct {
	Panic
}

// Error returns a privacy-safe summary ("panic (<type>)") that never
// interpolates the raw panic value.
func (e *PanicError) Error() string {
	if e == nil {
		return "panic (<nil>)"
	}
	typ := e.Type
	if typ == "" {
		typ = fmt.Sprintf("%T", e.Value)
	}
	return fmt.Sprintf("panic (%s)", typ)
}

// Unwrap returns e.Value when the panicked value implements [error], or nil.
func (e *PanicError) Unwrap() error {
	if e == nil {
		return nil
	}
	err, _ := e.Value.(error)
	return err
}

// AsPanicError extracts a [*PanicError] from err using [errors.As].
func AsPanicError(err error) (*PanicError, bool) {
	var target *PanicError
	if errors.As(err, &target) && target != nil {
		return target, true
	}
	return nil, false
}

func newPanic(recovered any, route RouteInfo, withStack bool) Panic {
	p := Panic{
		Value: recovered,
		Type:  fmt.Sprintf("%T", recovered),
		Route: route,
	}
	if withStack {
		p.Stack = debug.Stack()
	}
	return p
}

func isAbortHandler(recovered any) bool {
	if recovered == http.ErrAbortHandler {
		return true
	}
	err, ok := recovered.(error)
	return ok && errors.Is(err, http.ErrAbortHandler)
}

func extractRouteInfo[R Route](r R) RouteInfo {
	info := RouteInfo{
		Name:        r.Name(),
		OperationID: r.OperationID(),
		PathPattern: r.PathPattern(),
		Matched:     true,
	}
	var anyRoute any = r
	if g, ok := anyRoute.(interface{ OperationGroup() string }); ok {
		info.OperationGroup = g.OperationGroup()
	}
	if s, ok := anyRoute.(interface{ Summary() string }); ok {
		info.Summary = s.Summary()
	}
	return info
}

func mergeRouteInfo(primary, fallback RouteInfo) RouteInfo {
	if !primary.Matched {
		return fallback
	}
	if !fallback.Matched {
		return primary
	}
	if primary.Name == "" {
		primary.Name = fallback.Name
	}
	if primary.OperationID == "" {
		primary.OperationID = fallback.OperationID
	}
	if primary.OperationGroup == "" {
		primary.OperationGroup = fallback.OperationGroup
	}
	if primary.Summary == "" {
		primary.Summary = fallback.Summary
	}
	if primary.PathPattern == "" {
		primary.PathPattern = fallback.PathPattern
	}
	return primary
}

type stateKeyType struct{}

type requestState struct {
	cfg *config

	mu         sync.Mutex
	route      RouteInfo
	rePanicked bool
}

func newRequestState(cfg *config) *requestState {
	return &requestState{
		cfg: cfg,
	}
}

func stateFromContext(ctx context.Context) *requestState {
	if ctx == nil {
		return nil
	}
	st, _ := ctx.Value(stateKeyType{}).(*requestState)
	return st
}

func (s *requestState) setRoute(route RouteInfo) {
	if !route.Matched {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.route = route
}

func (s *requestState) getRoute() RouteInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.route
}

func (s *requestState) markRePanicked() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rePanicked = true
}

func (s *requestState) consumeRePanicked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	was := s.rePanicked
	s.rePanicked = false
	return was
}
