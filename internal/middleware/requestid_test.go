package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestID_GeneratesWhenAbsent(t *testing.T) {
	var seenInContext string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenInContext = RequestIDFromContext(r.Context())
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rw := httptest.NewRecorder()
	RequestID(next).ServeHTTP(rw, req)

	if seenInContext == "" {
		t.Fatal("expected a generated request id in context")
	}
	if got := rw.Header().Get(RequestIDHeader); got != seenInContext {
		t.Errorf("response header %s = %q, want %q", RequestIDHeader, got, seenInContext)
	}
}

func TestRequestID_ReusesIncomingHeader(t *testing.T) {
	const incoming = "caller-supplied-id"
	var seenInContext string
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenInContext = RequestIDFromContext(r.Context())
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set(RequestIDHeader, incoming)
	rw := httptest.NewRecorder()
	RequestID(next).ServeHTTP(rw, req)

	if seenInContext != incoming {
		t.Errorf("context request id = %q, want %q (should reuse incoming header)", seenInContext, incoming)
	}
	if got := rw.Header().Get(RequestIDHeader); got != incoming {
		t.Errorf("response header = %q, want %q", got, incoming)
	}
}

func TestRequestIDFromContext_EmptyWhenAbsent(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if got := RequestIDFromContext(req.Context()); got != "" {
		t.Errorf("RequestIDFromContext on bare context = %q, want \"\"", got)
	}
}

func TestNewRequestID_ProducesDistinctValues(t *testing.T) {
	a := NewRequestID()
	b := NewRequestID()
	if a == b {
		t.Errorf("expected distinct ids, got %q twice", a)
	}
	if len(a) != 16 {
		t.Errorf("len(id) = %d, want 16 hex chars", len(a))
	}
}
