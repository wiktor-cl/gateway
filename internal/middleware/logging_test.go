package middleware

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLogging_LogsRequestFields(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte("hello"))
	})

	handler := RequestID(Logging(logger)(next))
	req := httptest.NewRequest(http.MethodPost, "/api/users", nil)
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)

	out := buf.String()
	if !strings.Contains(out, "method=POST") {
		t.Errorf("log missing method=POST:\n%s", out)
	}
	if !strings.Contains(out, "path=/api/users") {
		t.Errorf("log missing path:\n%s", out)
	}
	if !strings.Contains(out, "status=201") {
		t.Errorf("log missing status=201:\n%s", out)
	}
	if !strings.Contains(out, "request_id=") {
		t.Errorf("log missing request_id:\n%s", out)
	}
}

func TestLogging_DefaultsStatusTo200WhenNotExplicitlySet(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("no explicit WriteHeader call"))
	})

	handler := Logging(logger)(next)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rw := httptest.NewRecorder()
	handler.ServeHTTP(rw, req)

	if !strings.Contains(buf.String(), "status=200") {
		t.Errorf("expected implicit 200 status logged, got:\n%s", buf.String())
	}
}
