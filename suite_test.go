package ogenrecover_test

import (
	"net/http"
	"net/url"
	"sync/atomic"
	"testing"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/ogen-contrib/ogen-recover"
)

func TestOgenrecover(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "ogenrecover Suite")
}

// fullRoute models an ogen-generated Route including optional OperationGroup and Summary methods.
type fullRoute struct {
	name           string
	operationID    string
	operationGroup string
	pathPattern    string
	summary        string
}

func (r fullRoute) Name() string           { return r.name }
func (r fullRoute) OperationID() string    { return r.operationID }
func (r fullRoute) OperationGroup() string { return r.operationGroup }
func (r fullRoute) PathPattern() string    { return r.pathPattern }
func (r fullRoute) Summary() string        { return r.summary }

// minimalRoute models a Route without optional OperationGroup or Summary methods.
type minimalRoute struct {
	name        string
	operationID string
	pathPattern string
}

func (r minimalRoute) Name() string        { return r.name }
func (r minimalRoute) OperationID() string { return r.operationID }
func (r minimalRoute) PathPattern() string { return r.pathPattern }

type stubRouter[R ogenrecover.Route] struct {
	findFn    func(method string, u *url.URL) (R, bool)
	handler   http.Handler
	findCalls atomic.Int64
}

func (s *stubRouter[R]) FindPath(method string, u *url.URL) (R, bool) {
	s.findCalls.Add(1)
	if s.findFn == nil {
		var zero R
		return zero, false
	}
	return s.findFn(method, u)
}

func (s *stubRouter[R]) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handler.ServeHTTP(w, r)
}

func (s *stubRouter[R]) FindCalls() int64 {
	return s.findCalls.Load()
}

func (s *stubRouter[R]) ResetFindCalls() {
	s.findCalls.Store(0)
}
