package redata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"time"
)

var (
	ErrNoData   = errors.New("no price data available for requested date")
	ErrAPIError = errors.New("REData API error")
)

const (
	defaultBaseURL = "https://apidatos.ree.es"
	pvpcSeriesID   = "1001"

	// spotSeriesID is "Precio mercado spot" (OMIE day-ahead, €/MWh) in the same
	// response as PVPC. Since the market moved to 15-minute products it comes in
	// quarter-hour values even with time_trunc=hour.
	spotSeriesID = "600"
)

type Client struct {
	http    *http.Client
	log     *slog.Logger
	baseURL string
}

func NewClient(log *slog.Logger) *Client {
	return &Client{
		http:    &http.Client{Timeout: 30 * time.Second},
		log:     log,
		baseURL: defaultBaseURL,
	}
}

// WithBaseURL points the client at another host (tests use an httptest server).
func (c *Client) WithBaseURL(u string) *Client {
	c.baseURL = u
	return c
}

// FetchPrices fetches hourly PVPC prices for the given date.
// Returns ErrNoData if prices are not yet published (e.g., tomorrow's prices before ~20:15 CET),
// including a successful response that lacks the PVPC series.
func (c *Client) FetchPrices(ctx context.Context, date time.Time) ([]HourlyPrice, error) {
	apiResp, err := c.fetchDay(ctx, date)
	if err != nil {
		return nil, err
	}
	return c.extractPVPC(apiResp)
}

// FetchSpotPrices fetches the day-ahead spot price for the given date (Madrid
// calendar day), averaged to hours. DateTime is the start of each hour; a DST
// change day has 23 or 25 entries, so key by DateTime rather than Hour.
// Returns ErrNoData while the day is not published (~13:00 CET the day before).
func (c *Client) FetchSpotPrices(ctx context.Context, date time.Time) ([]HourlyPrice, error) {
	apiResp, err := c.fetchDay(ctx, date)
	if err != nil {
		return nil, err
	}
	return c.extractSpot(apiResp)
}

// fetchDay calls precios-mercados-tiempo-real for one calendar day.
func (c *Client) fetchDay(ctx context.Context, date time.Time) (apiResponse, error) {
	dateStr := date.Format("2006-01-02")
	startDate := dateStr + "T00:00"
	endDate := dateStr + "T23:59"

	url := fmt.Sprintf(
		"%s/en/datos/mercados/precios-mercados-tiempo-real?start_date=%s&end_date=%s&time_trunc=hour&geo_limit=peninsular",
		c.baseURL, startDate, endDate,
	)

	c.log.Debug("fetching prices from REData", slog.String("url", url), slog.String("date", date.Format("2006-01-02")))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return apiResponse{}, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return apiResponse{}, fmt.Errorf("fetch prices: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return apiResponse{}, fmt.Errorf("read response body: %w", err)
	}

	if resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusNotFound {
		return apiResponse{}, ErrNoData
	}

	if resp.StatusCode != http.StatusOK {
		c.log.Warn("REData API non-200 response",
			slog.Int("status", resp.StatusCode),
			slog.String("url", url),
			slog.String("body", truncate(string(body), 500)),
		)

		var apiErr apiError
		if json.Unmarshal(body, &apiErr) == nil && len(apiErr.Errors) > 0 {
			detail := apiErr.Errors[0].Detail
			if detail == "" {
				detail = apiErr.Errors[0].Title
			}
			return apiResponse{}, fmt.Errorf("%w: %s", ErrAPIError, detail)
		}
		return apiResponse{}, fmt.Errorf("%w: HTTP %d", ErrAPIError, resp.StatusCode)
	}

	var apiResp apiResponse
	if err := json.Unmarshal(body, &apiResp); err != nil {
		return apiResponse{}, fmt.Errorf("parse response: %w", err)
	}
	return apiResp, nil
}

func (c *Client) extractPVPC(resp apiResponse) ([]HourlyPrice, error) {
	for _, series := range resp.Included {
		if series.ID != pvpcSeriesID {
			continue
		}

		prices := make([]HourlyPrice, 0, len(series.Attributes.Values))
		for _, v := range series.Attributes.Values {
			dt, err := time.Parse("2006-01-02T15:04:05.000-07:00", v.DateTime)
			if err != nil {
				c.log.Warn("skip price value with unparseable datetime", slog.String("datetime", v.DateTime), slog.Any("error", err))
				continue
			}
			prices = append(prices, HourlyPrice{
				DateTime: dt,
				Hour:     dt.Hour(),
				Price:    v.Value,
			})
		}

		sort.Slice(prices, func(i, j int) bool {
			return prices[i].Hour < prices[j].Hour
		})

		if len(prices) == 0 {
			return nil, ErrNoData
		}

		c.log.Info("fetched PVPC prices",
			slog.Int("count", len(prices)),
			slog.String("date", prices[0].DateTime.Format("2006-01-02")),
		)

		return prices, nil
	}

	// REE publishes the spot series before PVPC, so a successful response
	// without series 1001 means PVPC is not out yet, not that the API failed.
	return nil, fmt.Errorf("%w: PVPC series (id %s) not yet published", ErrNoData, pvpcSeriesID)
}

// extractSpot averages the spot series to hours. Quarter-hour values are
// grouped by the hour they fall in; an hour keeps whatever quarters exist.
func (c *Client) extractSpot(resp apiResponse) ([]HourlyPrice, error) {
	for _, series := range resp.Included {
		if series.ID != spotSeriesID {
			continue
		}

		type acc struct {
			start time.Time
			sum   float64
			n     int
		}
		byHour := make(map[int64]*acc)
		for _, v := range series.Attributes.Values {
			dt, err := time.Parse("2006-01-02T15:04:05.000-07:00", v.DateTime)
			if err != nil {
				c.log.Warn("skip spot value with unparseable datetime", slog.String("datetime", v.DateTime), slog.Any("error", err))
				continue
			}
			// Truncate works on absolute time, so an hour keeps its own offset
			// on a DST change day.
			start := dt.Truncate(time.Hour)
			key := start.Unix()
			a, ok := byHour[key]
			if !ok {
				a = &acc{start: start}
				byHour[key] = a
			}
			a.sum += v.Value
			a.n++
		}

		prices := make([]HourlyPrice, 0, len(byHour))
		for _, a := range byHour {
			prices = append(prices, HourlyPrice{
				DateTime: a.start,
				Hour:     a.start.Hour(),
				Price:    a.sum / float64(a.n),
			})
		}
		sort.Slice(prices, func(i, j int) bool {
			return prices[i].DateTime.Before(prices[j].DateTime)
		})
		if len(prices) == 0 {
			return nil, ErrNoData
		}
		return prices, nil
	}
	return nil, fmt.Errorf("%w: spot series (id %s) not yet published", ErrNoData, spotSeriesID)
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen] + "..."
}
