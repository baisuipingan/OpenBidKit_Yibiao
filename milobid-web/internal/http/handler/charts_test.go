package handler

import (
	"net/http"
	"testing"

	"github.com/labstack/echo/v4"
)

func TestChartsRoutesRegistered(t *testing.T) {
	e := echo.New()
	api := e.Group("/api")
	h := NewCharts(nil)
	h.Register(api)

	expected := map[string]bool{
		http.MethodGet + " /api/charts/list":             false,
		http.MethodPost + " /api/charts/ai-init-schedule": false,
		http.MethodPost + " /api/charts/save":             false,
		http.MethodPost + " /api/charts/:id/render":       false,
		http.MethodPost + " /api/charts/upload-basemap":   false,
		http.MethodDelete + " /api/charts/:id":            false,
	}
	for _, r := range e.Routes() {
		key := r.Method + " " + r.Path
		if _, ok := expected[key]; ok {
			expected[key] = true
		}
	}
	for k, found := range expected {
		if !found {
			t.Fatalf("missing charts route: %s", k)
		}
	}
}
