package ogenrecover_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"

	"github.com/ogen-go/ogen/middleware"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ogen-contrib/ogen-recover"
)

var _ = Describe("Middleware and PanicError", func() {
	Describe("PanicError helpers", func() {
		It("formats safe Error(), unwraps error values, and matches via AsPanicError", func() {
			var nilErr *ogenrecover.PanicError
			Expect(nilErr.Error()).To(Equal("panic (<nil>)"))
			Expect(nilErr.Unwrap()).To(BeNil())

			_, ok := ogenrecover.AsPanicError(nil)
			Expect(ok).To(BeFalse())

			_, ok = ogenrecover.AsPanicError(errors.New("plain error"))
			Expect(ok).To(BeFalse())

			// Empty Type falls back to %T of Value without leaking Value.
			manual := &ogenrecover.PanicError{
				Panic: ogenrecover.Panic{Value: "top-secret"},
			}
			Expect(manual.Error()).To(Equal("panic (string)"))
			Expect(manual.Error()).NotTo(ContainSubstring("top-secret"))
			Expect(manual.Unwrap()).To(BeNil())

			// Error value unwraps cleanly via errors.Is / errors.As.
			sentinel := errors.New("sensitive-sql-error")
			wrappedPanic := &ogenrecover.PanicError{
				Panic: ogenrecover.Panic{
					Value: sentinel,
					Type:  "*errors.errorString",
				},
			}
			Expect(wrappedPanic.Error()).To(Equal("panic (*errors.errorString)"))
			Expect(wrappedPanic.Error()).NotTo(ContainSubstring("sensitive-sql-error"))
			Expect(errors.Is(wrappedPanic, sentinel)).To(BeTrue())

			outer := fmt.Errorf("handler failed: %w", wrappedPanic)
			extracted, ok := ogenrecover.AsPanicError(outer)
			Expect(ok).To(BeTrue())
			Expect(extracted).To(Equal(wrappedPanic))
		})
	})

	Describe("standalone Middleware", func() {
		It("catches handler panics, populates RouteInfo from middleware.Request, runs OnPanic hooks, and returns *PanicError", func() {
			var hookOrder []string
			var captured ogenrecover.Panic
			var capturedReq *http.Request

			mw := ogenrecover.Middleware(
				ogenrecover.WithOnPanic(func(_ context.Context, r *http.Request, p ogenrecover.Panic) {
					hookOrder = append(hookOrder, "hook-1")
					captured = p
					capturedReq = r
				}),
				ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, _ ogenrecover.Panic) {
					hookOrder = append(hookOrder, "hook-2")
				}),
			)

			// 1. Non-panicking call passes through untouched.
			resp, err := mw(middleware.Request{
				Context:       context.Background(),
				OperationName: "GetItem",
				OperationID:   "Items_get",
			}, func(_ middleware.Request) (middleware.Response, error) {
				return middleware.Response{Type: "ok-response"}, nil
			})
			Expect(err).NotTo(HaveOccurred())
			Expect(resp.Type).To(Equal("ok-response"))
			Expect(hookOrder).To(BeEmpty())

			// 2. Panicking handler with error value -> *PanicError with safe Error() and Unwrap().
			boomErr := errors.New("secret-backend-detail")
			rawReq := httptest.NewRequest(http.MethodDelete, "/v1/items/99", nil)
			resp, err = mw(middleware.Request{
				Context:          rawReq.Context(),
				OperationName:    "DeleteItem",
				OperationID:      "Items_delete",
				OperationSummary: "Delete an item",
				Raw:              rawReq,
			}, func(_ middleware.Request) (middleware.Response, error) {
				panic(boomErr)
			})

			Expect(resp).To(Equal(middleware.Response{}))
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(Equal("panic (*errors.errorString)"))
			Expect(err.Error()).NotTo(ContainSubstring("secret-backend-detail"))
			Expect(errors.Is(err, boomErr)).To(BeTrue())

			pe, ok := ogenrecover.AsPanicError(err)
			Expect(ok).To(BeTrue())
			Expect(pe.Value).To(Equal(boomErr))
			Expect(pe.Type).To(Equal("*errors.errorString"))
			Expect(pe.Stack).NotTo(BeEmpty())
			Expect(pe.Route).To(Equal(ogenrecover.RouteInfo{
				Name:        "DeleteItem",
				OperationID: "Items_delete",
				Summary:     "Delete an item",
				Matched:     true,
			}))

			Expect(hookOrder).To(Equal([]string{"hook-1", "hook-2"}))
			Expect(captured.Route).To(Equal(pe.Route))
			Expect(capturedReq).To(Equal(rawReq))
		})

		It("handles nil Context, WithStack(false), WithRePanic(true), and http.ErrAbortHandler", func() {
			var hookCalled bool
			var got ogenrecover.Panic

			mwNoStack := ogenrecover.Middleware(
				ogenrecover.WithStack(false),
				ogenrecover.WithOnPanic(func(ctx context.Context, _ *http.Request, p ogenrecover.Panic) {
					Expect(ctx).NotTo(BeNil())
					hookCalled = true
					got = p
				}),
			)

			// Nil Context falls back to background context cleanly.
			_, err := mwNoStack(middleware.Request{OperationName: "NoCtxOp"}, func(_ middleware.Request) (middleware.Response, error) {
				panic("no-ctx-panic")
			})
			Expect(hookCalled).To(BeTrue())
			Expect(got.Stack).To(BeNil())
			Expect(err.Error()).To(Equal("panic (string)"))

			// http.ErrAbortHandler re-panics untouched without invoking hooks.
			hookCalled = false
			Expect(func() {
				_, _ = mwNoStack(middleware.Request{
					Context:       context.Background(),
					OperationName: "AbortOp",
				}, func(_ middleware.Request) (middleware.Response, error) {
					panic(http.ErrAbortHandler)
				})
			}).To(PanicWith(http.ErrAbortHandler))
			Expect(hookCalled).To(BeFalse())

			// WithRePanic(true) runs hooks and re-panics instead of returning *PanicError.
			var rePanicCalled bool
			mwRePanic := ogenrecover.Middleware(
				ogenrecover.WithRePanic(true),
				ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
					rePanicCalled = true
					got = p
				}),
			)
			Expect(func() {
				_, _ = mwRePanic(middleware.Request{
					Raw: httptest.NewRequest(http.MethodGet, "/repanic", nil),
				}, func(_ middleware.Request) (middleware.Response, error) {
					panic("repanic-mw")
				})
			}).To(PanicWith("repanic-mw"))
			Expect(rePanicCalled).To(BeTrue())
			Expect(got.Value).To(Equal("repanic-mw"))
		})
	})

	Describe("paired inside Wrap / WrapHandler", func() {
		It("avoids double recovery, inherits outer options, enriches RouteInfo, and still lets Wrap catch panics in Handler.NewError", func() {
			mw := ogenrecover.Middleware()
			var hookCalls int
			var capturedPanics []ogenrecover.Panic
			var outerErrHandlerCalls int

			router := &stubRouter[fullRoute]{
				findFn: func(_ string, _ *url.URL) (fullRoute, bool) {
					return fullRoute{
						name:           "UpdateItem",
						operationID:    "Items_update",
						operationGroup: "Items",
						pathPattern:    "/v1/items/{item_id}",
						summary:        "Update an item",
					}, true
				},
				handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					ogenReq := middleware.Request{
						Context:          r.Context(),
						OperationName:    "UpdateItem",
						OperationID:      "Items_update",
						OperationSummary: "Update an item",
						Raw:              r,
					}
					_, err := mw(ogenReq, func(_ middleware.Request) (middleware.Response, error) {
						panic("handler-crash")
					})
					if err != nil {
						// Simulates ogen calling Handler.NewError(ctx, err).
						if r.URL.Query().Get("panic_in_new_error") == "1" {
							panic("new-error-crash")
						}
						pe, ok := ogenrecover.AsPanicError(err)
						Expect(ok).To(BeTrue())
						w.Header().Set("Content-Type", "application/problem+json")
						w.WriteHeader(http.StatusInternalServerError)
						_, _ = fmt.Fprintf(w, `{"detail":"%s"}`, pe.Error())
						return
					}
					w.WriteHeader(http.StatusOK)
				}),
			}

			wrapped := ogenrecover.Wrap(
				router,
				ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
					hookCalls++
					capturedPanics = append(capturedPanics, p)
				}),
				ogenrecover.WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, _ ogenrecover.Panic) {
					outerErrHandlerCalls++
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = w.Write([]byte("outer-fallback"))
				}),
			)

			// 1. Handler panic caught by Middleware -> converted to *PanicError -> formatted by NewError.
			// OnPanic invoked exactly once; outer Wrap error handler NOT invoked.
			rec := httptest.NewRecorder()
			wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodPatch, "/v1/items/1", nil))

			Expect(hookCalls).To(Equal(1))
			Expect(outerErrHandlerCalls).To(Equal(0))
			Expect(router.FindCalls()).To(Equal(int64(1)))
			Expect(rec.Code).To(Equal(http.StatusInternalServerError))
			Expect(rec.Header().Get("Content-Type")).To(Equal("application/problem+json"))
			Expect(rec.Body.String()).To(Equal(`{"detail":"panic (string)"}`))
			Expect(capturedPanics[0].Route).To(Equal(ogenrecover.RouteInfo{
				Name:           "UpdateItem",
				OperationID:    "Items_update",
				OperationGroup: "Items",
				Summary:        "Update an item",
				PathPattern:    "/v1/items/{item_id}",
				Matched:        true,
			}))

			// 2. If Handler.NewError itself panics afterward, outer Wrap catches that new panic.
			hookCalls = 0
			capturedPanics = nil
			rec2 := httptest.NewRecorder()
			wrapped.ServeHTTP(rec2, httptest.NewRequest(http.MethodPatch, "/v1/items/1?panic_in_new_error=1", nil))

			Expect(hookCalls).To(Equal(2))
			Expect(outerErrHandlerCalls).To(Equal(1))
			Expect(rec2.Body.String()).To(Equal("outer-fallback"))
			Expect(capturedPanics[0].Value).To(Equal("handler-crash"))
			Expect(capturedPanics[1].Value).To(Equal("new-error-crash"))
		})

		It("does not double-invoke OnPanic when Middleware has WithRePanic(true) inside Wrap", func() {
			var hookCalls int
			var outerErrCalled bool

			mw := ogenrecover.Middleware(ogenrecover.WithRePanic(true))

			wrapped := ogenrecover.WrapHandler(
				http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					_, _ = mw(middleware.Request{
						Context:       r.Context(),
						OperationName: "WebhookOp",
						OperationID:   "Webhooks_handle",
						Raw:           r,
					}, func(_ middleware.Request) (middleware.Response, error) {
						panic("repanic-inside-wrap")
					})
				}),
				ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, _ ogenrecover.Panic) {
					hookCalls++
				}),
				ogenrecover.WithErrorHandler(func(w http.ResponseWriter, _ *http.Request, p ogenrecover.Panic) {
					outerErrCalled = true
					Expect(p.Route.OperationID).To(Equal("Webhooks_handle"))
					w.WriteHeader(http.StatusInternalServerError)
				}),
			)

			rec := httptest.NewRecorder()
			wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/order", nil))

			Expect(hookCalls).To(Equal(1))
			Expect(outerErrCalled).To(BeTrue())
			Expect(rec.Code).To(Equal(http.StatusInternalServerError))
		})

		It("backfills webhook RouteInfo for post-middleware panics under WrapHandler", func() {
			mw := ogenrecover.Middleware()
			var captured ogenrecover.Panic

			wrapped := ogenrecover.WrapHandler(
				http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
					_, err := mw(middleware.Request{
						Context:          r.Context(),
						OperationName:    "OrderPaidWebhook",
						OperationID:      "Webhooks_orderPaid",
						OperationSummary: "Order paid event",
						Raw:              r,
					}, func(_ middleware.Request) (middleware.Response, error) {
						return middleware.Response{}, nil
					})
					Expect(err).NotTo(HaveOccurred())
					// Simulates a panic during response encoding after Middleware returns.
					panic("encode-crash")
				}),
				ogenrecover.WithOnPanic(func(_ context.Context, _ *http.Request, p ogenrecover.Panic) {
					captured = p
				}),
			)

			rec := httptest.NewRecorder()
			wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhooks/orders", nil))

			Expect(rec.Code).To(Equal(http.StatusInternalServerError))
			Expect(captured.Value).To(Equal("encode-crash"))
			Expect(captured.Route).To(Equal(ogenrecover.RouteInfo{
				Name:        "OrderPaidWebhook",
				OperationID: "Webhooks_orderPaid",
				Summary:     "Order paid event",
				Matched:     true,
			}))
		})
	})
})
