package redata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// quarterValues builds a quarter-hour series for one local day starting at
// start, each stamped with its Madrid offset as REE does.
func quarterValues(start time.Time, quarters int, value func(i int) float64) []apiPriceValue {
	madrid, _ := time.LoadLocation("Europe/Madrid")
	vals := make([]apiPriceValue, quarters)
	for i := range quarters {
		t := start.Add(time.Duration(i) * 15 * time.Minute).In(madrid)
		vals[i] = apiPriceValue{Value: value(i), DateTime: t.Format("2006-01-02T15:04:05.000-07:00")}
	}
	return vals
}

func testClient() *Client {
	return NewClient(slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestExtractSpotAveragesQuarters(t *testing.T) {
	madrid, _ := time.LoadLocation("Europe/Madrid")
	start := time.Date(2026, 12, 10, 0, 0, 0, 0, madrid)
	// Quarter i of hour h is 100+h + i%4: the hourly mean is 100+h+1.5.
	spot := apiSeries{ID: spotSeriesID, Attributes: apiSeriesAttrs{Values: quarterValues(start, 96, func(i int) float64 {
		return float64(100+i/4) + float64(i%4)
	})}}
	pvpc := apiSeries{ID: pvpcSeriesID, Attributes: apiSeriesAttrs{Values: pvpcValues(24)}}

	prices, err := testClient().extractSpot(apiResponse{Included: []apiSeries{pvpc, spot}})
	if err != nil {
		t.Fatal(err)
	}
	if len(prices) != 24 {
		t.Fatalf("len = %d, want 24", len(prices))
	}
	for h, p := range prices {
		if want := float64(100+h) + 1.5; math.Abs(p.Price-want) > 1e-9 {
			t.Errorf("hour %d price = %v, want %v", h, p.Price, want)
		}
		if !p.DateTime.Equal(start.Add(time.Duration(h) * time.Hour)) {
			t.Errorf("hour %d starts %v", h, p.DateTime)
		}
	}
}

func TestExtractSpotDSTDay(t *testing.T) {
	madrid, _ := time.LoadLocation("Europe/Madrid")
	start := time.Date(2026, 3, 29, 0, 0, 0, 0, madrid) // 23-hour day
	spot := apiSeries{ID: spotSeriesID, Attributes: apiSeriesAttrs{Values: quarterValues(start, 92, func(int) float64 { return 50 })}}

	prices, err := testClient().extractSpot(apiResponse{Included: []apiSeries{spot}})
	if err != nil {
		t.Fatal(err)
	}
	if len(prices) != 23 {
		t.Fatalf("len = %d, want 23", len(prices))
	}
	for i := 1; i < len(prices); i++ {
		if d := prices[i].DateTime.Sub(prices[i-1].DateTime); d != time.Hour {
			t.Fatalf("gap %v between %v and %v", d, prices[i-1].DateTime, prices[i].DateTime)
		}
	}
}

func TestExtractSpotMissing(t *testing.T) {
	pvpc := apiSeries{ID: pvpcSeriesID, Attributes: apiSeriesAttrs{Values: pvpcValues(24)}}
	_, err := testClient().extractSpot(apiResponse{Included: []apiSeries{pvpc}})
	if !errors.Is(err, ErrNoData) {
		t.Fatalf("err = %v, want ErrNoData", err)
	}
}

func TestFetchSpotPricesHTTP(t *testing.T) {
	madrid, _ := time.LoadLocation("Europe/Madrid")
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, madrid)

	var publish bool
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		if !publish {
			w.WriteHeader(http.StatusBadGateway)
			fmt.Fprint(w, `{"errors":[{"status":"502","title":"Internal error","detail":"The requested data is currently unavailable."}]}`)
			return
		}
		resp := apiResponse{Included: []apiSeries{
			{ID: spotSeriesID, Attributes: apiSeriesAttrs{Values: quarterValues(day, 96, func(i int) float64 { return float64(i / 4) })}},
		}}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	c := testClient().WithBaseURL(srv.URL)

	if _, err := c.FetchSpotPrices(context.Background(), day); !errors.Is(err, ErrNoData) {
		t.Fatalf("unpublished: err = %v, want ErrNoData", err)
	}
	if want := "start_date=2026-12-10T00:00&end_date=2026-12-10T23:59"; len(gotQuery) < len(want) || gotQuery[:len(want)] != want {
		t.Errorf("query = %q", gotQuery)
	}

	publish = true
	prices, err := c.FetchSpotPrices(context.Background(), day)
	if err != nil {
		t.Fatal(err)
	}
	if len(prices) != 24 || prices[23].Price != 23 {
		t.Fatalf("got %d prices, last %+v", len(prices), prices[len(prices)-1])
	}

	// PVPC is untouched by the refactor: the same response has no 1001 series.
	if _, err := c.FetchPrices(context.Background(), day); !errors.Is(err, ErrNoData) {
		t.Fatalf("pvpc: err = %v, want ErrNoData", err)
	}
}
