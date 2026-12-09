package sessiondb

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
)

func TestMigrateEventsAddsVendorColumnsToOldTable(t *testing.T) {
	db, err := sqlx.Open("sqlite", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, err = db.Exec(`
		CREATE TABLE site_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT, agent_id TEXT NOT NULL,
			battery_name TEXT NOT NULL DEFAULT '', kind TEXT NOT NULL,
			detail TEXT NOT NULL DEFAULT '', started_at TEXT NOT NULL, ended_at TEXT
		);
		INSERT INTO site_events (agent_id, battery_name, kind, detail, started_at)
		VALUES ('a', 'ess', 'battery_unreachable', 'Disconnected', '2026-12-01T10:00:00Z');
	`)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := migrateEvents(db); err != nil {
			t.Fatalf("migrate: %v", err)
		}
	}

	s := &Store{db: db}
	open, err := s.OpenEvents("a")
	if err != nil {
		t.Fatal(err)
	}
	if len(open) != 1 || open[0].Kind != "battery_unreachable" || open[0].Device != "" || open[0].Code != "" {
		t.Fatalf("old row after migration: %+v", open)
	}

	at := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	for i, want := range []bool{true, false} {
		inserted, err := s.OpenVendorEvent("a", "ess", "vendor_alarm", "ESS 5", "3105", "", "Battery Pack Overtemperature", at)
		if err != nil {
			t.Fatal(err)
		}
		if inserted != want {
			t.Errorf("open #%d: inserted %v, want %v", i+1, inserted, want)
		}
	}
	// Another device with the same code is its own alarm.
	if inserted, err := s.OpenVendorEvent("a", "ess", "vendor_alarm", "ESS 6", "3105", "", "Battery Pack Overtemperature", at); err != nil || !inserted {
		t.Fatalf("second device: inserted %v, err %v", inserted, err)
	}
	if err := s.CloseVendorEvent("a", "ess", "vendor_alarm", "ESS 5", "3105", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	vendor, err := s.OpenBatteryEvents("a", "ess", "vendor_alarm")
	if err != nil {
		t.Fatal(err)
	}
	if len(vendor) != 1 || vendor[0].Device != "ESS 6" {
		t.Errorf("open vendor events %+v, want only ESS 6", vendor)
	}
}
