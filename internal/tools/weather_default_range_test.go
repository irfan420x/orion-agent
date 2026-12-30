package tools

import (
	"testing"
	"time"
)

func TestWeatherDailyOmittedDatesDefaultTodayTomorrow(t *testing.T) {
	now := time.Date(2026, 12, 29, 22, 52, 0, 0, time.UTC)
	a := weatherArgs{Place: "Bangladesh", Granularity: "daily", Timezone: "Asia/Dhaka"}
	start, end, err := validateWeatherArgsAt(&a, now)
	if err != nil {
		t.Fatalf("omitted dates must default, got %v", err)
	}
	// 22:52 UTC = 04:52 next day in Dhaka.
	if got := start.Format("2006-01-02"); got != "2026-12-30" {
		t.Errorf("start=%s want 2026-12-30", got)
	}
	if got := end.Format("2006-01-02"); got != "2026-12-31" {
		t.Errorf("end=%s want 2026-12-31", got)
	}
	if a.StartDate != "2026-12-30" || a.EndDate != "2026-12-31" {
		t.Errorf("args not filled: %q %q", a.StartDate, a.EndDate)
	}
}

func TestWeatherOneDateDefaultsOtherSameDay(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	a := weatherArgs{Place: "Dhaka", Granularity: "daily", StartDate: "2026-12-30"}
	_, end, err := validateWeatherArgsAt(&a, now)
	if err != nil {
		t.Fatal(err)
	}
	if got := end.Format("2006-01-02"); got != "2026-12-30" {
		t.Errorf("end=%s want same day", got)
	}
}
