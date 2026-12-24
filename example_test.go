package ogenrecover_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/ogen-go/ogen/middleware"

	"github.com/ogen-contrib/ogen-recover"
)

type exampleRoute struct {
	name, id, group, pattern string
}

func (r exampleRoute) Name() string           { return r.name }
func (r exampleRoute) OperationID() string    { return r.id }
func (r exampleRoute) OperationGroup() string { return r.group }
func (r exampleRoute) PathPattern() string    { return r.pattern }

type exampleServer struct{}

func (s *exampleServer) FindPath(method string, u *url.URL) (exampleRoute, bool) {
	if method == http.MethodGet && u.Path == "/v1/items/42" {
		return exampleRoute{
			name:    "GetItem",
			id:      "Items_get",
			group:   "Items",
			pattern: "/v1/items/{item_id}",
		}, true
	}
	return exampleRoute{}, false
}

func (s *exampleServer) ServeHTTP(_ http.ResponseWriter, _ *http.Request) {
	panic("unexpected nil pointer")
}

func ExampleWrap() {
	srv := &exampleServer{}

	handler := ogenrecover.Wrap(
		srv,
		ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
			fmt.Printf("hook: op=%s route=%s type=%s has_stack=%t\n",
				p.Route.OperationID,
				p.Route.PathPattern,
				p.Type,
				len(p.Stack) > 0,
			)
		}),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/items/42", nil))
	fmt.Printf("status=%d body=%q\n", rec.Code, rec.Body.String())

	// Output:
	// hook: op=Items_get route=/v1/items/{item_id} type=string has_stack=true
	// status=500 body="Internal Server Error\n"
}

func ExampleWrapHandler() {
	srv := &exampleServer{}

	handler := ogenrecover.WrapHandler(
		srv,
		ogenrecover.WithFinder(srv),
		ogenrecover.WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, p ogenrecover.Panic) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"title":"Internal Server Error","operation":"%s"}`, p.Route.OperationID)
		}),
	)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/items/42", nil))
	fmt.Printf("status=%d content_type=%s body=%s\n",
		rec.Code,
		rec.Header().Get("Content-Type"),
		rec.Body.String(),
	)

	// Output:
	// status=500 content_type=application/problem+json body={"title":"Internal Server Error","operation":"Items_get"}
}

func ExampleMiddleware() {
	mw := ogenrecover.Middleware(
		ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
			fmt.Printf("hook: op=%s type=%s\n", p.Route.OperationID, p.Type)
		}),
	)

	_, err := mw(middleware.Request{
		Context:       context.Background(),
		OperationName: "GetItem",
		OperationID:   "Items_get",
	}, func(_ middleware.Request) (middleware.Response, error) {
		panic("sensitive internal state")
	})

	if pe, ok := ogenrecover.AsPanicError(err); ok {
		fmt.Printf("error=%q op=%s\n", pe.Error(), pe.Route.OperationID)
	}

	// Output:
	// hook: op=Items_get type=string
	// error="panic (string)" op=Items_get
}
