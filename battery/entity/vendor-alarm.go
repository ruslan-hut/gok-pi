package entity

// VendorAlarm levels. An empty level is an alarm whose vendor table gives no
// severity (the Huawei LUNA2000B cabinet).
const (
	AlarmLevelMajor   = "major"
	AlarmLevelMinor   = "minor"
	AlarmLevelWarning = "warning"
)

// VendorAlarm is one alarm a battery's own equipment reports as active.
type VendorAlarm struct {
	// Device is the piece of equipment that raised it: "SmartLogger", "ESS 5".
	Device string `json:"device"`
	// Code is the vendor's alarm ID, with the sub-ID where there is one: "1100-5".
	Code  string `json:"code"`
	Level string `json:"level,omitempty"`
	Name  string `json:"name"`
}

// Key identifies the alarm within one battery: the same code can be raised by
// two devices at once.
func (a VendorAlarm) Key() string { return a.Device + "/" + a.Code }

// Notifiable reports whether the start of the alarm is worth an email: major
// alarms, and those whose vendor table gives no severity (decided 2026-12-09,
// P-192: every LUNA2000B cabinet alarm counts).
func (a VendorAlarm) Notifiable() bool {
	return a.Level == AlarmLevelMajor || a.Level == ""
}
