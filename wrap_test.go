package ogenrecover_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ogen-contrib/ogen-recover"
)

type controllerRecorder struct {
	*httptest.ResponseRecorder
	flushed       bool
	hijacked      bool
	writeDeadline time.Time
	statusCodes   []int
}

func newControllerRecorder() *controllerRecorder {
	return &controllerRecorder{
		ResponseRecorder: httptest.NewRecorder(),
	}
}

func (c *controllerRecorder) WriteHeader(statusCode int) {
	c.statusCodes = append(c.statusCodes, statusCode)
	if statusCode >= 100 && statusCode <= 199 {
		return
	}
	c.ResponseRecorder.WriteHeader(statusCode)
}

func (c *controllerRecorder) Flush() {
	c.flushed = true
}

func (c *controllerRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	c.hijacked = true
	return nil, nil, nil
}

func (c *controllerRecorder) SetWriteDeadline(deadline time.Time) error {
	c.writeDeadline = deadline
	return nil
}

var _ = Describe("Wrap and WrapHandler", func() {
	It("recovers panics lazily via FindPath, invokes WithOnPanic hooks in order, and writes a safe 500 response", func() {
		router := &stubRouter[fullRoute]{
			findFn: func(method string, u *url.URL) (fullRoute, bool) {
				if method == http.MethodGet && u.Path == "/v1/items/42" {
					return fullRoute{
						name:           "GetItem",
						operationID:    "Items_get",
						operationGroup: "Items",
						pathPattern:    "/v1/items/{item_id}",
						summary:        "Retrieve an item",
					}, true
				}
				return fullRoute{}, false
			},
			handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("panic") == "1" {
					panic("secret-db-password-leak")
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			}),
		}

		var hookOrder []string
		var captured ogenrecover.Panic
		var capturedPath string

		type ctxKey struct{}
		handler := ogenrecover.Wrap(
			router,
			nil,
			ogenrecover.WithOnPanic(nil),
			ogenrecover.WithOnPanic(func(ctx context.Context, r *http.Request, p ogenrecover.Panic) {
				Expect(ctx.Value(ctxKey{})).To(Equal("req-val"))
				hookOrder = append(hookOrder, "first")
				captured = p
				capturedPath = r.URL.Path
			}),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, _ ogenrecover.Panic) {
				hookOrder = append(hookOrder, "second")
			}),
		)

		// 1. Normal request: FindPath is NOT called (lazy route resolution).
		okRec := httptest.NewRecorder()
		handler.ServeHTTP(okRec, httptest.NewRequest(http.MethodGet, "/v1/items/42", nil))
		Expect(okRec.Code).To(Equal(http.StatusOK))
		Expect(okRec.Body.String()).To(Equal("ok"))
		Expect(router.FindCalls()).To(Equal(int64(0)))
		Expect(hookOrder).To(BeEmpty())

		// 2. Panicking request: FindPath called once, hooks run in order, safe 500 body.
		req := httptest.NewRequest(http.MethodGet, "/v1/items/42?panic=1", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxKey{}, "req-val"))
		panicRec := httptest.NewRecorder()

		Expect(func() {
			handler.ServeHTTP(panicRec, req)
		}).NotTo(Panic())

		Expect(router.FindCalls()).To(Equal(int64(1)))
		Expect(hookOrder).To(Equal([]string{"first", "second"}))
		Expect(capturedPath).To(Equal("/v1/items/42"))
		Expect(captured.Value).To(Equal("secret-db-password-leak"))
		Expect(captured.Type).To(Equal("string"))
		Expect(captured.Stack).NotTo(BeEmpty())
		Expect(string(captured.Stack)).To(ContainSubstring("runtime/debug.Stack"))
		Expect(captured.Route).To(Equal(ogenrecover.RouteInfo{
			Name:           "GetItem",
			OperationID:    "Items_get",
			OperationGroup: "Items",
			Summary:        "Retrieve an item",
			PathPattern:    "/v1/items/{item_id}",
			Matched:        true,
		}))

		Expect(panicRec.Code).To(Equal(http.StatusInternalServerError))
		Expect(panicRec.Body.String()).To(Equal("Internal Server Error\n"))
		Expect(panicRec.Body.String()).NotTo(ContainSubstring("secret-db-password-leak"))
		Expect(panicRec.Body.String()).NotTo(ContainSubstring("goroutine"))
	})

	It("supports minimal Route implementations, unmatched routes, nil Finder, and nil URL", func() {
		router := &stubRouter[minimalRoute]{
			findFn: func(_ string, u *url.URL) (minimalRoute, bool) {
				if u.Path == "/minimal" {
					return minimalRoute{
						name:        "MinOp",
						operationID: "Min_op",
						pathPattern: "/minimal",
					}, true
				}
				return minimalRoute{}, false
			},
			handler: http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				panic(errors.New("boom"))
			}),
		}

		var got ogenrecover.Panic
		wrapped := ogenrecover.WrapHandler(
			router,
			ogenrecover.WithFinder[minimalRoute](nil),
			ogenrecover.WithFinder(router),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
				got = p
			}),
		)

		// Minimal matched route
		wrapped.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/minimal", nil))
		Expect(got.Route).To(Equal(ogenrecover.RouteInfo{
			Name:        "MinOp",
			OperationID: "Min_op",
			PathPattern: "/minimal",
			Matched:     true,
		}))
		Expect(got.Type).To(Equal("*errors.errorString"))

		// Unmatched route
		wrapped.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/unknown", nil))
		Expect(got.Route).To(Equal(ogenrecover.RouteInfo{}))

		// Nil URL does not panic inside Finder
		nilURLReq := httptest.NewRequest(http.MethodGet, "/nil", nil)
		nilURLReq.URL = nil
		wrapped.ServeHTTP(httptest.NewRecorder(), nilURLReq)
		Expect(got.Route).To(Equal(ogenrecover.RouteInfo{}))
	})

	It("overrides the 500 response via WithErrorHandler when !wroteHeader and skips it after final status or body write", func() {
		var errorHandlerCalls int
		var onPanicCalls int

		errHandler := func(w http.ResponseWriter, _ *http.Request, p ogenrecover.Panic) {
			errorHandlerCalls++
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprintf(w, `{"title":"Internal Error","type":"%s"}`, p.Type)
		}

		// 1. Panic before headers written -> custom error handler runs.
		h1 := ogenrecover.WrapHandler(
			http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				panic("before-header")
			}),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, _ ogenrecover.Panic) {
				onPanicCalls++
			}),
			ogenrecover.WithErrorHandler(errHandler),
		)
		rec1 := httptest.NewRecorder()
		h1.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/a", nil))
		Expect(onPanicCalls).To(Equal(1))
		Expect(errorHandlerCalls).To(Equal(1))
		Expect(rec1.Code).To(Equal(http.StatusInternalServerError))
		Expect(rec1.Header().Get("Content-Type")).To(Equal("application/problem+json"))
		Expect(rec1.Body.String()).To(Equal(`{"title":"Internal Error","type":"string"}`))

		// 2. Panic after final WriteHeader (>= 200) -> OnPanic runs, error handler skipped.
		h2 := ogenrecover.WrapHandler(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusAccepted)
				panic("after-status")
			}),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, _ ogenrecover.Panic) {
				onPanicCalls++
			}),
			ogenrecover.WithErrorHandler(errHandler),
		)
		rec2 := httptest.NewRecorder()
		h2.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/b", nil))
		Expect(onPanicCalls).To(Equal(2))
		Expect(errorHandlerCalls).To(Equal(1))
		Expect(rec2.Code).To(Equal(http.StatusAccepted))
		Expect(rec2.Body.String()).To(BeEmpty())

		// 3. Panic after Write() -> OnPanic runs, error handler skipped.
		h3 := ogenrecover.WrapHandler(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte("partial-chunk"))
				panic("after-body")
			}),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, _ ogenrecover.Panic) {
				onPanicCalls++
			}),
			ogenrecover.WithErrorHandler(errHandler),
		)
		rec3 := httptest.NewRecorder()
		h3.ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/c", nil))
		Expect(onPanicCalls).To(Equal(3))
		Expect(errorHandlerCalls).To(Equal(1))
		Expect(rec3.Code).To(Equal(http.StatusOK))
		Expect(rec3.Body.String()).To(Equal("partial-chunk"))

		// 4. WithErrorHandler(nil) restores default safe 500 handler.
		h4 := ogenrecover.WrapHandler(
			http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				panic("reset-default")
			}),
			ogenrecover.WithErrorHandler(errHandler),
			ogenrecover.WithErrorHandler(nil),
		)
		rec4 := httptest.NewRecorder()
		h4.ServeHTTP(rec4, httptest.NewRequest(http.MethodGet, "/d", nil))
		Expect(errorHandlerCalls).To(Equal(1))
		Expect(rec4.Code).To(Equal(http.StatusInternalServerError))
		Expect(rec4.Body.String()).To(Equal("Internal Server Error\n"))
	})

	It("does not let 1xx informational WriteHeader suppress error writing and preserves http.ResponseController via Unwrap()", func() {
		var customCalled bool
		deadline := time.Now().Add(5 * time.Second).Truncate(time.Second)

		handler := ogenrecover.WrapHandler(
			http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				rc := http.NewResponseController(w)
				Expect(rc.SetWriteDeadline(deadline)).To(Succeed())
				Expect(rc.Flush()).To(Succeed())
				_, _, err := rc.Hijack()
				Expect(err).NotTo(HaveOccurred())

				w.Header().Add("Link", "</app.js>; rel=preload; as=script")
				w.WriteHeader(http.StatusEarlyHints)
				w.WriteHeader(http.StatusContinue)
				panic("after-informational")
			}),
			ogenrecover.WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, _ ogenrecover.Panic) {
				customCalled = true
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("recovered-after-1xx"))
			}),
		)

		rec := newControllerRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/early", nil))

		Expect(customCalled).To(BeTrue())
		Expect(rec.flushed).To(BeTrue())
		Expect(rec.hijacked).To(BeTrue())
		Expect(rec.writeDeadline).To(Equal(deadline))
		Expect(rec.statusCodes).To(Equal([]int{
			http.StatusEarlyHints,
			http.StatusContinue,
			http.StatusInternalServerError,
		}))
		Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		Expect(rec.Body.String()).To(Equal("recovered-after-1xx"))
	})

	It("re-panics http.ErrAbortHandler (direct and wrapped) untouched without calling FindPath, hooks, or writing a response", func() {
		var hookCalled bool
		var errHandlerCalled bool

		router := &stubRouter[fullRoute]{
			findFn: func(_ string, _ *url.URL) (fullRoute, bool) {
				return fullRoute{name: "AbortOp", pathPattern: "/abort"}, true
			},
			handler: http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("wrapped") == "1" {
					panic(fmt.Errorf("stream aborted: %w", http.ErrAbortHandler))
				}
				panic(http.ErrAbortHandler)
			}),
		}

		wrapped := ogenrecover.Wrap(
			router,
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, _ ogenrecover.Panic) {
				hookCalled = true
			}),
			ogenrecover.WithErrorHandler(func(_ http.ResponseWriter, _ *http.Request, _ ogenrecover.Panic) {
				errHandlerCalled = true
			}),
		)

		rec1 := httptest.NewRecorder()
		Expect(func() {
			wrapped.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/abort", nil))
		}).To(PanicWith(http.ErrAbortHandler))
		Expect(router.FindCalls()).To(Equal(int64(0)))
		Expect(hookCalled).To(BeFalse())
		Expect(errHandlerCalled).To(BeFalse())
		Expect(rec1.Body.Len()).To(Equal(0))

		rec2 := httptest.NewRecorder()
		Expect(func() {
			wrapped.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/abort?wrapped=1", nil))
		}).To(PanicWith(MatchError(http.ErrAbortHandler)))
		Expect(router.FindCalls()).To(Equal(int64(0)))
		Expect(hookCalled).To(BeFalse())
		Expect(errHandlerCalled).To(BeFalse())
		Expect(rec2.Body.Len()).To(Equal(0))
	})

	It("supports WithStack(false), WithRePanic(true), and panic(nil)", func() {
		var got ogenrecover.Panic
		var errHandlerCalled bool

		// 1. WithStack(false) omits Panic.Stack.
		noStack := ogenrecover.WrapHandler(
			http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				panic("no-stack")
			}),
			ogenrecover.WithStack(false),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
				got = p
			}),
		)
		noStack.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/nostack", nil))
		Expect(got.Value).To(Equal("no-stack"))
		Expect(got.Stack).To(BeNil())

		// 2. WithRePanic(true) runs OnPanic hooks and re-panics without writing a response.
		var rePanicHookCalled bool
		rePanicHandler := ogenrecover.WrapHandler(
			http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				panic("bubble-up")
			}),
			ogenrecover.WithRePanic(true),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
				rePanicHookCalled = true
				got = p
			}),
			ogenrecover.WithErrorHandler(func(_ http.ResponseWriter, _ *http.Request, _ ogenrecover.Panic) {
				errHandlerCalled = true
			}),
		)
		rec := httptest.NewRecorder()
		Expect(func() {
			rePanicHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/repanic", nil))
		}).To(PanicWith("bubble-up"))
		Expect(rePanicHookCalled).To(BeTrue())
		Expect(errHandlerCalled).To(BeFalse())
		Expect(rec.Body.Len()).To(Equal(0))

		// 3. panic(nil) is recovered as *runtime.PanicNilError in Go 1.21+.
		nilPanicHandler := ogenrecover.WrapHandler(
			http.HandlerFunc(func(_ http.ResponseWriter, _ *http.Request) {
				panic(nil)
			}),
			ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
				got = p
			}),
		)
		nilRec := httptest.NewRecorder()
		Expect(func() {
			nilPanicHandler.ServeHTTP(nilRec, httptest.NewRequest(http.MethodGet, "/nilpanic", nil))
		}).NotTo(Panic())
		Expect(nilRec.Code).To(Equal(http.StatusInternalServerError))
		Expect(got.Type).To(Equal("*runtime.PanicNilError"))
	})
})
