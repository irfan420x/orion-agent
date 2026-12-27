package tools

// F21: structured weather tool. The provider proposes place/coords,
// explicit dates, granularity and units; Orion resolves the place
// through the location geocode seam (no fixed place list), fetches
// Open-Meteo, and returns evidence with place, timezone, date range,
// granularity limitation, units and source timestamp explicit.
// Evening asks get hourly rows or a stated daily limitation; a week
// ask gets every dated day; no source means no invented numbers.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/irfan/orion/internal/permissions"
)

type f21GeoFake struct {
	places []place
	calls  int
	lastQ  string
}

func (f *f21GeoFake) Name() string { return "FakeGeo" }
func (f *f21GeoFake) Geocode(_ context.Context, address string, _ int) ([]place, string, error) {
	f.calls++
	f.lastQ = address
	return f.places, "", nil
}
func (f *f21GeoFake) SearchPlaces(context.Context, string, *coords, int) ([]place, string, error) {
	return nil, "", errors.New("unused")
}
func (f *f21GeoFake) ReverseGeocode(context.Context, coords) (place, bool, error) {
	return place{}, false, errors.New("unused")
}
func (f *f21GeoFake) NearbyPlaces(context.Context, string, coords, int) ([]place, string, error) {
	return nil, "", errors.New("unused")
}
func (f *f21GeoFake) Route(context.Context, coords, coords, string) (routeResult, error) {
	return routeResult{}, errors.New("unused")
}

type f21FetchFake struct {
	body  string
	err   error
	calls int
	lastQ url.Values
}

func f21Tool(geo *f21GeoFake, fetch *f21FetchFake) *weatherTool {
	return &weatherTool{
		loc: &locationService{provider: geo, cache: newLocationCache()},
		fetchForecast: func(_ context.Context, q url.Values) ([]byte, error) {
			fetch.calls++
			fetch.lastQ = q
			if fetch.err != nil {
				return nil, fetch.err
			}
			return []byte(fetch.body), nil
		},
		now: func() time.Time { return time.Date(2026, 12, 27, 0, 30, 0, 0, time.UTC) },
	}
}

func f21GeoPlace() *f21GeoFake {
	return &f21GeoFake{places: []place{{
		Name: "Exampleton", Address: "Example District, Exampleland",
		Coords: coords{Lat: 23.4607, Lon: 91.1809}, DistanceM: -1,
	}}}
}

func f21Exec(t *testing.T, tool *weatherTool, args string) (string, error) {
	t.Helper()
	return tool.Execute(context.Background(), json.RawMessage(args))
}

const f21DailyWeek = `{
  "latitude": 23.46, "longitude": 91.18, "timezone": "Asia/Dhaka", "utc_offset_seconds": 21600,
  "daily_units": {"time":"iso8601","weather_code":"wmo code","temperature_2m_max":"°C","temperature_2m_min":"°C","precipitation_sum":"mm","precipitation_probability_max":"%","wind_speed_10m_max":"km/h"},
  "daily": {
    "time": ["2027-01-04","2027-01-05","2027-01-06","2027-01-07","2027-01-08","2027-01-09","2027-01-10"],
    "weather_code": [1,2,61,3,0,1,2],
    "temperature_2m_max": [28.1,28.4,26.0,27.2,29.0,28.8,28.2],
    "temperature_2m_min": [19.2,19.5,20.1,19.8,18.9,19.0,19.4],
    "precipitation_sum": [0,0,4.2,0.1,0,0,0.3],
    "precipitation_probability_max": [10,20,80,30,5,10,40],
    "wind_speed_10m_max": [12.3,11.0,18.5,13.1,10.2,10.8,12.0]
  }
}`

func TestF21WeatherNextWeekDailyFullRange(t *testing.T) {
	geo, fetch := f21GeoPlace(), &f21FetchFake{body: f21DailyWeek}
	tool := f21Tool(geo, fetch)
	out, err := f21Exec(t, tool, `{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-10","granularity":"daily","units":"metric"}`)
	if err != nil {
		t.Fatalf("weather: %v", err)
	}
	for _, want := range []string{
		"Exampleton", "Example District, Exampleland", "23.46070, 91.18090",
		"date_range=2027-01-04..2027-01-10", "granularity=daily",
		"timezone: Asia/Dhaka (UTC+06:00)", "source: Open-Meteo",
		"fetched_at=2026-12-27T00:30:00Z", "°C", "mm", "%", "km/h",
		"2027-01-04:", "2027-01-05:", "2027-01-06:", "2027-01-07:",
		"2027-01-08:", "2027-01-09:", "2027-01-10:", "28.1",
		"whole-day",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if geo.calls != 1 || geo.lastQ != "Exampleton" {
		t.Errorf("geocode calls=%d q=%q, want the provider place via the location seam", geo.calls, geo.lastQ)
	}
	q := fetch.lastQ
	if q.Get("start_date") != "2027-01-04" || q.Get("end_date") != "2027-01-10" ||
		q.Get("timezone") != "auto" || q.Get("latitude") != "23.4607" || q.Get("longitude") != "91.1809" ||
		!strings.Contains(q.Get("daily"), "temperature_2m_max") {
		t.Errorf("forecast query = %v, want explicit range/timezone/coords/daily vars", q)
	}
	if tool.RiskClass() != permissions.ClassNetwork || permissions.Classify("weather") != permissions.ClassNetwork {
		t.Errorf("weather must be ClassNetwork in tool and gate")
	}
	summary := permissions.RequestSummary("weather", `{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-10","granularity":"daily"}`)
	for _, want := range []string{"Exampleton", "2027-01-04", "2027-01-10", "daily"} {
		if !strings.Contains(summary, want) {
			t.Errorf("gate summary %q missing %q", summary, want)
		}
	}
}

func f21HourlyBody() string {
	var times, temps strings.Builder
	for h := 0; h < 24; h++ {
		if h > 0 {
			times.WriteString(",")
			temps.WriteString(",")
		}
		fmt.Fprintf(&times, "%q", fmt.Sprintf("2026-12-27T%02d:00", h))
		fmt.Fprintf(&temps, "%.1f", 20+float64(h)/10)
	}
	zeros := strings.TrimSuffix(strings.Repeat("0,", 24), ",")
	codes := strings.TrimSuffix(strings.Repeat("1,", 24), ",")
	winds := strings.TrimSuffix(strings.Repeat("8.5,", 24), ",")
	return fmt.Sprintf(`{
  "latitude": 23.46, "longitude": 91.18, "timezone": "Asia/Dhaka", "utc_offset_seconds": 21600,
  "hourly_units": {"time":"iso8601","temperature_2m":"°C","precipitation_probability":"%%","precipitation":"mm","weather_code":"wmo code","wind_speed_10m":"km/h"},
  "hourly": {"time": [%s], "temperature_2m": [%s], "precipitation_probability": [%s],
             "precipitation": [%s], "weather_code": [%s], "wind_speed_10m": [%s]}
}`, times.String(), temps.String(), zeros, zeros, codes, winds)
}

func TestF21WeatherEveningHourly(t *testing.T) {
	geo, fetch := f21GeoPlace(), &f21FetchFake{body: f21HourlyBody()}
	out, err := f21Exec(t, f21Tool(geo, fetch),
		`{"place":"Exampleton","start_date":"2026-12-27","end_date":"2026-12-27","granularity":"hourly","start_hour":18,"end_hour":21,"part_of_day":"evening"}`)
	if err != nil {
		t.Fatalf("weather: %v", err)
	}
	for _, want := range []string{
		"granularity=hourly", "hours=18..21", "part_of_day=evening",
		"2026-12-27T18:00", "2026-12-27T19:00", "2026-12-27T20:00", "2026-12-27T21:00",
		"timezone: Asia/Dhaka", "fetched_at=2026-12-27T00:30:00Z",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"2026-12-27T17:00", "2026-12-27T22:00"} {
		if strings.Contains(out, unwanted) {
			t.Errorf("evening window leaked %q:\n%s", unwanted, out)
		}
	}
	if !strings.Contains(fetch.lastQ.Get("hourly"), "temperature_2m") {
		t.Errorf("forecast query = %v, want hourly vars", fetch.lastQ)
	}
}

func TestF21WeatherDailyPartOfDayLimitation(t *testing.T) {
	geo, fetch := f21GeoPlace(), &f21FetchFake{body: f21DailyWeek}
	out, err := f21Exec(t, f21Tool(geo, fetch),
		`{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-04","granularity":"daily","part_of_day":"evening"}`)
	if err != nil {
		t.Fatalf("weather: %v", err)
	}
	for _, want := range []string{"limitation:", "daily", "whole-day", "not evening-specific", "2027-01-04:"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "2027-01-05:") {
		t.Errorf("single-day ask leaked another day:\n%s", out)
	}
}

func TestF21WeatherUnknownPlaceNoNumbers(t *testing.T) {
	geo, fetch := &f21GeoFake{}, &f21FetchFake{body: f21DailyWeek}
	out, err := f21Exec(t, f21Tool(geo, fetch),
		`{"place":"Nowhereville","start_date":"2027-01-04","end_date":"2027-01-10","granularity":"daily"}`)
	if err != nil {
		t.Fatalf("weather: %v", err)
	}
	if fetch.calls != 0 {
		t.Errorf("forecast fetched %d times for an unknown place, want 0 (no substituted city)", fetch.calls)
	}
	for _, want := range []string{"Nowhereville", "not found", "no forecast numbers"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "°C") || strings.Contains(out, "Singapore") {
		t.Errorf("unknown place produced numbers or a substituted city:\n%s", out)
	}
}

func TestF21WeatherSourceFailureNoInventedNumbers(t *testing.T) {
	geo := f21GeoPlace()
	_, err := f21Exec(t, f21Tool(geo, &f21FetchFake{err: errors.New("backend down")}),
		`{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-10","granularity":"daily"}`)
	if err == nil || !strings.Contains(err.Error(), "no forecast numbers") || strings.Contains(err.Error(), "°C") {
		t.Errorf("source failure err = %v, want honest no-numbers error", err)
	}
	bad := strings.Replace(f21DailyWeek, "28.1", "999", 1)
	_, err = f21Exec(t, f21Tool(f21GeoPlace(), &f21FetchFake{body: bad}),
		`{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-10","granularity":"daily"}`)
	if err == nil || !strings.Contains(err.Error(), "no forecast numbers") {
		t.Errorf("out-of-range payload err = %v, want rejected, no invented numbers", err)
	}
}

func TestF21WeatherValidationAndCurrentCoords(t *testing.T) {
	geo, fetch := f21GeoPlace(), &f21FetchFake{body: f21DailyWeek}
	tool := f21Tool(geo, fetch)
	for _, args := range []string{
		`{"start_date":"2027-01-04","end_date":"2027-01-10","granularity":"daily"}`,
		`{"place":"Exampleton","lat":23.4,"lon":91.1,"start_date":"2027-01-04","end_date":"2027-01-10"}`,
		`{"place":"Exampleton","start_date":"2027-01-10","end_date":"2027-01-04"}`,
		`{"place":"Exampleton","start_date":"2027-01-01","end_date":"2027-01-20","granularity":"daily"}`,
		`{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-04","granularity":"daily","start_hour":18,"end_hour":21}`,
		`{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-04","granularity":"weekly"}`,
		`{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-04","units":"kelvin"}`,
		`{"place":"Exampleton","start_date":"2027-01-04","end_date":"2027-01-04","timezone":"Not/AZone"}`,
		`{"lat":91,"lon":91.1,"granularity":"current"}`,
	} {
		if _, err := f21Exec(t, tool, args); err == nil {
			t.Errorf("args %s accepted, want invalid_args", args)
		}
	}
	if geo.calls != 0 || fetch.calls != 0 {
		t.Errorf("invalid args reached network: geocode=%d fetch=%d, want 0/0", geo.calls, fetch.calls)
	}

	current := `{
  "latitude": 1.35, "longitude": 103.82, "timezone": "Asia/Singapore", "utc_offset_seconds": 28800,
  "current_units": {"time":"iso8601","temperature_2m":"°F","relative_humidity_2m":"%","apparent_temperature":"°F","precipitation":"inch","weather_code":"wmo code","wind_speed_10m":"mp/h"},
  "current": {"time":"2026-12-27T08:30","temperature_2m":84.2,"relative_humidity_2m":79,
              "apparent_temperature":91.4,"precipitation":0,"weather_code":2,"wind_speed_10m":7.5}
}`
	fetch2 := &f21FetchFake{body: current}
	out, err := f21Exec(t, f21Tool(&f21GeoFake{}, fetch2),
		`{"lat":1.3521,"lon":103.8198,"granularity":"current","units":"imperial","timezone":"Asia/Singapore"}`)
	if err != nil {
		t.Fatalf("current weather: %v", err)
	}
	for _, want := range []string{
		"coordinates 1.35210, 103.81980", "granularity=current",
		"timezone: Asia/Singapore (UTC+08:00)", "observation_time=2026-12-27T08:30",
		"fetched_at=2026-12-27T00:30:00Z", "84.2 °F", "79 %", "mp/h", "units=imperial",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if fetch2.lastQ.Get("temperature_unit") != "fahrenheit" || fetch2.lastQ.Get("timezone") != "Asia/Singapore" {
		t.Errorf("forecast query = %v, want imperial + explicit timezone", fetch2.lastQ)
	}
}

// Vega ac0eeb3: a partially-missing hourly window must state a
// limitation naming the missing hours, and duplicate hourly rows
// must not multiply output past the 8 KiB weather cap.
func TestF21WeatherHourlyMissingAndDuplicateBounded(t *testing.T) {
	var times, temps, zeros, codes, winds strings.Builder
	add := func(ts string, temp float64) {
		if times.Len() > 0 {
			times.WriteString(",")
			temps.WriteString(",")
			zeros.WriteString(",")
			codes.WriteString(",")
			winds.WriteString(",")
		}
		fmt.Fprintf(&times, "%q", ts)
		fmt.Fprintf(&temps, "%.1f", temp)
		zeros.WriteString("0")
		codes.WriteString("1")
		winds.WriteString("8.5")
	}
	for i := 0; i < 300; i++ {
		add("2026-12-27T18:00", 21.8)
	}
	add("2026-12-27T20:00", 20.0)
	body := fmt.Sprintf(`{
  "timezone": "Asia/Dhaka", "utc_offset_seconds": 21600,
  "hourly_units": {"time":"iso8601","temperature_2m":"°C","precipitation_probability":"%%","precipitation":"mm","weather_code":"wmo code","wind_speed_10m":"km/h"},
  "hourly": {"time": [%s], "temperature_2m": [%s], "precipitation_probability": [%s],
             "precipitation": [%s], "weather_code": [%s], "wind_speed_10m": [%s]}
}`, times.String(), temps.String(), zeros.String(), zeros.String(), codes.String(), winds.String())
	out, err := f21Exec(t, f21Tool(f21GeoPlace(), &f21FetchFake{body: body}),
		`{"place":"Exampleton","start_date":"2026-12-27","end_date":"2026-12-27","granularity":"hourly","start_hour":18,"end_hour":21,"part_of_day":"evening"}`)
	if err != nil {
		t.Fatalf("weather: %v", err)
	}
	if n := strings.Count(out, "2026-12-27T18:00"); n != 1 {
		t.Errorf("duplicate 18:00 row emitted %d times, want 1:\n%.500s", n, out)
	}
	if len(out) >= 8*1024 {
		t.Errorf("output %d bytes, want under the 8 KiB weather cap", len(out))
	}
	for _, want := range []string{"limitation:", "2026-12-27T19:00", "2026-12-27T21:00", "no forecast numbers"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing-window limitation missing %q:\n%s", want, out)
		}
	}
}
