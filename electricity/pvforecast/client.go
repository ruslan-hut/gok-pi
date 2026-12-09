// Package pvforecast reads hourly plane-of-array irradiance forecasts from
// Open-Meteo (no key needed) and turns them into PV power.
package pvforecast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const defaultBaseURL = "https://api.open-meteo.com"

// ErrAPI is a forecast the service refused or could not produce.
var ErrAPI = errors.New("open-meteo error")

// Plane is the orientation of the modules. Azimuth follows Open-Meteo:
// 0 = south, −90 = east, 90 = west. Tilt is degrees from horizontal.
type Plane struct {
	Latitude  float64
	Longitude float64
	Tilt      float64
	Azimuth   float64
}

// Client fetches global_tilted_irradiance with timeouts and retries.
type Client struct {
	http     *http.Client
	log      *slog.Logger
	baseURL  string
	attempts int
	backoff  time.Duration
}

func NewClient(log *slog.Logger) *Client {
	return &Client{
		http:     &http.Client{Timeout: 20 * time.Second},
		log:      log.With(slog.String("component", "pv-forecast")),
		baseURL:  defaultBaseURL,
		attempts: 3,
		backoff:  5 * time.Second,
	}
}

// WithBaseURL points the client at another host; backoff shortens retries
// (tests use an httptest server and a millisecond backoff).
func (c *Client) WithBaseURL(u string, backoff time.Duration) *Client {
	c.baseURL = u
	c.backoff = backoff
	return c
}

type apiResponse struct {
	Hourly struct {
		Time []string   `json:"time"`
		GTI  []*float64 `json:"global_tilted_irradiance"`
	} `json:"hourly"`
}

type apiError struct {
	Error  bool   `json:"error"`
	Reason string `json:"reason"`
}

// GTI returns the forecast plane-of-array irradiance in W/m², averaged over
// each UTC hour, keyed by the hour's start, for the UTC dates from..to
// inclusive. Open-Meteo stamps radiation with the end of the hour it averages
// (value at 13:00 is the mean of 12:00–13:00), so values are moved back an hour
// here. Missing values are left out.
func (c *Client) GTI(ctx context.Context, plane Plane, from, to time.Time) (map[time.Time]float64, error) {
	q := url.Values{}
	q.Set("latitude", strconv.FormatFloat(plane.Latitude, 'f', 4, 64))
	q.Set("longitude", strconv.FormatFloat(plane.Longitude, 'f', 4, 64))
	q.Set("hourly", "global_tilted_irradiance")
	q.Set("tilt", strconv.FormatFloat(plane.Tilt, 'f', 1, 64))
	q.Set("azimuth", strconv.FormatFloat(plane.Azimuth, 'f', 1, 64))
	q.Set("timezone", "GMT")
	q.Set("start_date", from.UTC().Format("2006-01-02"))
	// One more day so the last hour's end-stamped value (00:00 next day) is in.
	q.Set("end_date", to.UTC().AddDate(0, 0, 1).Format("2006-01-02"))
	u := c.baseURL + "/v1/forecast?" + q.Encode()

	var lastErr error
	for attempt := 1; attempt <= c.attempts; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(c.backoff * time.Duration(attempt-1)):
			}
		}
		out, retry, err := c.fetch(ctx, u)
		if err == nil {
			return out, nil
		}
		lastErr = err
		if !retry {
			break
		}
		c.log.Warn("pv forecast attempt failed", slog.Int("attempt", attempt), slog.Any("error", err))
	}
	return nil, lastErr
}

func (c *Client) fetch(ctx context.Context, u string) (map[time.Time]float64, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, ctx.Err() == nil, fmt.Errorf("fetch forecast: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, true, fmt.Errorf("read forecast: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		var ae apiError
		reason := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if json.Unmarshal(body, &ae) == nil && ae.Reason != "" {
			reason += ": " + ae.Reason
		}
		retry := resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests
		return nil, retry, fmt.Errorf("%w: %s", ErrAPI, reason)
	}

	var ar apiResponse
	if err := json.Unmarshal(body, &ar); err != nil {
		return nil, false, fmt.Errorf("parse forecast: %w", err)
	}
	if len(ar.Hourly.Time) != len(ar.Hourly.GTI) {
		return nil, false, fmt.Errorf("%w: %d times, %d values", ErrAPI, len(ar.Hourly.Time), len(ar.Hourly.GTI))
	}
	out := make(map[time.Time]float64, len(ar.Hourly.Time))
	for i, ts := range ar.Hourly.Time {
		if ar.Hourly.GTI[i] == nil {
			continue
		}
		end, err := time.Parse("2006-01-02T15:04", ts)
		if err != nil {
			return nil, false, fmt.Errorf("parse forecast time %q: %w", ts, err)
		}
		out[end.UTC().Add(-time.Hour)] = math.Max(0, *ar.Hourly.GTI[i])
	}
	if len(out) == 0 {
		return nil, false, fmt.Errorf("%w: empty forecast", ErrAPI)
	}
	return out, false, nil
}

// PowerKW converts irradiance to AC power: coefficient kW per kW/m² of
// plane-of-array irradiance, capped at the inverter AC limit.
func PowerKW(gtiWm2, coefficient, acCapKW float64) float64 {
	return math.Min(acCapKW, math.Max(0, coefficient*gtiWm2/1000))
}
