package email

import (
	"strings"
	"testing"
	"time"
)

func TestRenderVendorAlarm(t *testing.T) {
	at := time.Date(2026, 12, 9, 14, 5, 0, 0, time.UTC)
	tests := []struct {
		name        string
		alarms      []VendorAlarmLine
		wantSubject string
		wantBody    []string
	}{
		{
			name:        "one",
			alarms:      []VendorAlarmLine{{Device: "ESS 5", Code: "3116", Name: "Pack Thermal Runaway"}},
			wantSubject: "GOK-Pi: El Pedernoso: Pack Thermal Runaway",
			wantBody:    []string{"Pack Thermal Runaway", "3116", "ESS 5", "not specified", "BAT-ELP", "15:05"},
		},
		{
			name: "several",
			alarms: []VendorAlarmLine{
				{Device: "SmartLogger", Code: "1115-1", Level: "major", Name: "24V Power Failure"},
				{Device: "ESS 6", Code: "3105", Name: "Battery Pack Overtemperature"},
			},
			wantSubject: "GOK-Pi: El Pedernoso: 2 battery alarms",
			wantBody:    []string{"24V Power Failure", "major", "Battery Pack Overtemperature", "ESS 6"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			subject, html, err := RenderVendorAlarm(VendorAlarmAlert{
				AgentID: "elp", DeviceName: "El Pedernoso", Battery: "BAT-ELP",
				Timezone: "Europe/Madrid", At: at, Alarms: tt.alarms,
			})
			if err != nil {
				t.Fatal(err)
			}
			if subject != tt.wantSubject {
				t.Errorf("subject %q, want %q", subject, tt.wantSubject)
			}
			for _, want := range tt.wantBody {
				if !strings.Contains(html, want) {
					t.Errorf("body lacks %q", want)
				}
			}
		})
	}

	if _, _, err := RenderVendorAlarm(VendorAlarmAlert{AgentID: "a"}); err == nil {
		t.Error("no alarms: want an error")
	}
}
