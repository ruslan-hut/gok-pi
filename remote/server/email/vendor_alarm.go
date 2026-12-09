package email

import (
	"fmt"
	"strings"
	"time"
)

// VendorAlarmLine is one alarm in a vendor alarm email.
type VendorAlarmLine struct {
	Device string
	Code   string
	Level  string // empty when the vendor table gives none
	Name   string
}

// VendorAlarmAlert is the alarms a battery's own equipment raised in one
// reading (P-192).
type VendorAlarmAlert struct {
	AgentID    string
	DeviceName string
	Battery    string
	Timezone   string
	At         time.Time
	Alarms     []VendorAlarmLine
}

type vendorAlarmView struct {
	Title      string
	Heading    string
	AgentID    string
	DeviceName string
	Battery    string
	At         string
	Alarms     []VendorAlarmLine
}

// RenderVendorAlarm produces (subject, htmlBody) for the start of vendor alarms.
func RenderVendorAlarm(a VendorAlarmAlert) (string, string, error) {
	if len(a.Alarms) == 0 {
		return "", "", fmt.Errorf("render vendor alarm email: no alarms")
	}
	name := strings.TrimSpace(a.DeviceName)
	if name == "" {
		name = a.AgentID
	}

	subject := fmt.Sprintf("%s: %s", name, a.Alarms[0].Name)
	if n := len(a.Alarms); n > 1 {
		subject = fmt.Sprintf("%s: %d battery alarms", name, n)
	}
	alarms := make([]VendorAlarmLine, len(a.Alarms))
	for i, l := range a.Alarms {
		if l.Level == "" {
			l.Level = "not specified"
		}
		alarms[i] = l
	}
	view := vendorAlarmView{
		Title:      subject,
		Heading:    fmt.Sprintf("Alarm raised on %s", name),
		AgentID:    a.AgentID,
		DeviceName: name,
		Battery:    a.Battery,
		At:         formatTimeLocal(a.At, a.Timezone),
		Alarms:     alarms,
	}

	var buf strings.Builder
	if err := templates.ExecuteTemplate(&buf, "vendor_alarm.gohtml", view); err != nil {
		return "", "", fmt.Errorf("render vendor alarm email: %w", err)
	}
	return "GOK-Pi: " + subject, buf.String(), nil
}
