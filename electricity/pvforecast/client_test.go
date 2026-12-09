package pvforecast

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testClient(url string) *Client {
	return NewClient(slog.New(slog.NewTextHandler(io.Discard, nil))).WithBaseURL(url, time.Millisecond)
}

const fixture = `{"hourly":{"time":["2026-12-10T08:00","2026-12-10T09:00","2026-12-10T10:00","2026-12-10T11:00"],
"global_tilted_irradiance":[0.0,192.7,null,594.8]}}`

func TestGTIShiftsToHourStart(t *testing.T) {
	var query string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		fmt.Fprint(w, fixture)
	}))
	defer srv.Close()

	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	got, err := testClient(srv.URL).GTI(context.Background(), Plane{Latitude: 1, Longitude: 2, Tilt: 30, Azimuth: 0}, day, day)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := got[time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)]; !ok || v != 192.7 {
		t.Errorf("08:00 = %v (%v), want 192.7 (the value stamped 09:00)", v, ok)
	}
	if _, ok := got[time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)]; ok {
		t.Errorf("null value kept")
	}
	if len(got) != 3 {
		t.Errorf("len = %d, want 3", len(got))
	}
	for _, want := range []string{"hourly=global_tilted_irradiance", "tilt=30.0", "azimuth=0.0", "timezone=GMT", "start_date=2026-12-10", "end_date=2026-12-11"} {
		if !contains(query, want) {
			t.Errorf("query %q lacks %q", query, want)
		}
	}
}

func TestGTIRetriesServerErrors(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, fixture)
	}))
	defer srv.Close()

	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	if _, err := testClient(srv.URL).GTI(context.Background(), Plane{}, day, day); err != nil {
		t.Fatalf("err = %v after %d calls", err, calls.Load())
	}
	if calls.Load() != 3 {
		t.Errorf("calls = %d, want 3", calls.Load())
	}
}

func TestGTIDoesNotRetryBadRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":true,"reason":"Latitude must be in range of -90 to 90°"}`)
	}))
	defer srv.Close()

	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	_, err := testClient(srv.URL).GTI(context.Background(), Plane{}, day, day)
	if !errors.Is(err, ErrAPI) || !contains(err.Error(), "Latitude") {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("calls = %d, want 1", calls.Load())
	}
}

func TestPowerKW(t *testing.T) {
	if got := PowerKW(500, 44, 50); got != 22 {
		t.Errorf("PowerKW = %v, want 22", got)
	}
	if got := PowerKW(1200, 44, 50); got != 50 {
		t.Errorf("capped PowerKW = %v, want 50", got)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }
