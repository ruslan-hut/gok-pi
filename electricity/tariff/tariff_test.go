package tariff

import (
	"math"
	"testing"
	"time"
)

func TestPeriod(t *testing.T) {
	madrid, _ := time.LoadLocation("Europe/Madrid")
	cal, err := NewCalendar([]string{"12-08", "2026-04-06"})
	if err != nil {
		t.Fatal(err)
	}
	at := func(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, madrid) }

	tests := []struct {
		name string
		t    time.Time
		want int
	}{
		{"winter weekday night", at(2026, 12, 9, 3), 6},
		{"winter weekday 08 flat", at(2026, 12, 9, 8), 2},
		{"winter weekday 10 peak", at(2026, 12, 9, 10), 1},
		{"winter weekday 15 flat", at(2026, 12, 9, 15), 2},
		{"winter weekday 19 peak", at(2026, 12, 9, 19), 1},
		{"winter weekday 23 flat", at(2026, 12, 9, 23), 2},
		{"holiday MM-DD", at(2026, 12, 8, 12), 6},
		{"holiday YYYY-MM-DD", at(2026, 4, 6, 12), 6},
		{"dated holiday not repeated", at(2027, 4, 6, 12), 4}, // a Tuesday
		{"saturday", at(2026, 12, 12, 12), 6},
		{"march peak", at(2026, 3, 10, 10), 2},
		{"june flat", at(2026, 6, 10, 15), 4},
		{"august peak", at(2026, 8, 10, 12), 3},
		{"april peak", at(2026, 4, 14, 20), 4},
		{"october flat", at(2026, 10, 14, 8), 5},
	}
	for _, tt := range tests {
		if got := cal.Period(tt.t); got != tt.want {
			t.Errorf("%s (%v): period %d, want %d", tt.name, tt.t, got, tt.want)
		}
	}
}

func TestCalendarRejectsBadHoliday(t *testing.T) {
	for _, h := range []string{"13-01", "2026-13-01", "1-1", ""} {
		if _, err := NewCalendar([]string{h}); err == nil {
			t.Errorf("holiday %q accepted", h)
		}
	}
}

func TestIndexedBuy(t *testing.T) {
	p := Indexed{K: 1.02, AdderEurMWh: 12, Loss: 0.1, Tax: 1.05,
		ATR: [6]float64{0.03, 0.02, 0.012, 0.008, 0.004, 0.002}}
	want := 1.05 * (1.02*(100+12)*1.1/1000 + 0.03)
	if got := p.Buy(100, 1); math.Abs(got-want) > 1e-12 {
		t.Fatalf("buy = %v, want %v", got, want)
	}
	if got, want := p.Buy(0, 6), 1.05*(1.02*12*1.1/1000+0.002); math.Abs(got-want) > 1e-12 {
		t.Fatalf("buy P6 = %v, want %v", got, want)
	}
}
