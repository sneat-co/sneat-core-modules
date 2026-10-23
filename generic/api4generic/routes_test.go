package api4generic

import (
	"net/http"
	"testing"
)

func TestRegisterHttpRoutes(t *testing.T) {
	var handlers []http.HandlerFunc
	RegisterHttpRoutes(func(method, path string, handler http.HandlerFunc) {
		handlers = append(handlers, handler)
	})
	if len(handlers) != 3 {
		t.Fatalf("expected 3 handlers, got %d", len(handlers))
	}
	for _, h := range handlers {
		h(nil, nil)
	}
}
