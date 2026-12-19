package main

import (
	"github.com/go-chi/chi/v5"
	"net/http"
	"testing"
)

func TestPublicMCPLabelLookupReadOnly(t *testing.T) {
	router := newPublicMCPBackendRouter(nil, nil).(chi.Router)
	if !router.Match(chi.NewRouteContext(), http.MethodGet, "/api/labels") ||
		router.Match(chi.NewRouteContext(), http.MethodPost, "/api/labels") {
		t.Fatal("inbox lookup requires only the label list route")
	}
}
