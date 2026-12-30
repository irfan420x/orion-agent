package tools

// F21 structured weather tool.
//
// The provider interprets the request (language, "evening", "next
// week", negation, quotation) and proposes explicit arguments:
// a place name or coordinates, a date range, a granularity
// (current/daily/hourly, with an hour window for part-of-day asks),
// a timezone and units. Orion never parses the user's words, never
// substitutes a default city and keeps no fixed place list: a place
// name resolves through the location geocode seam (location.go,
// cached + rate-limited), and the forecast comes from the fixed
// Open-Meteo host through the same SSRF-guarded fetch as the
// location provider.
//
// The result is structured evidence with the resolved place,
// timezone, requested date range, granularity, units, source and
// retrieval timestamp explicit. Daily rows are labelled whole-day
// values; a part-of-day ask served with daily (or unfiltered
// hourly) data carries an explicit limitation instead of dressing
// daily numbers up as evening numbers. Unknown place, source
// failure or a malformed/out-of-range payload yields no forecast
// numbers at all — never invented ones.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/irfan/orion/internal/model"
	"github.com/irfan/orion/internal/permissions"
)

const openMeteoBaseURL = "https://api.open-meteo.com"

func init() {
	RegisterFactory("weather", func(deps ToolDeps) (Tool, error) {
		svc, err := sharedLocationService(deps.TrustedEgressCIDRs, deps.TrustedProxies)
		if err != nil {
			return nil, err
		}
		osm, ok := svc.provider.(*osmProvider)
		if !ok {
			return nil, fmt.Errorf("tools: weather requires the OSM location provider seam")
		}
		return &weatherTool{
			loc: svc,
			fetchForecast: func(ctx context.Context, q url.Values) ([]byte, error) {
				return osm.doJSON(ctx, "open-meteo", "Open-Meteo", http.MethodGet,
					openMeteoBaseURL+"/v1/forecast?"+q.Encode(), nil, 15*time.Second)
			},
			now: time.Now,
		}, nil
	})
}

type weatherTool struct {
	loc           *locationService
	fetchForecast func(ctx context.Context, q url.Values) ([]byte, error)
	now           func() time.Time
}

func (t *weatherTool) Name() string { return "weather" }

func (t *weatherTool) RiskClass() permissions.Class { return permissions.ClassNetwork }

func (t *weatherTool) Description() string {
	return "Structured weather forecast (Open-Meteo; place names resolved via OpenStreetMap geocode). " +
		"You turn the request into explicit arguments: place (the place the user named — if none is named and no approved location is in context, ask instead of assuming one) or lat/lon, start_date/end_date (YYYY-MM-DD; a week ask is the full 7-day range), granularity current/daily/hourly, and for a part-of-day ask (evening, morning) granularity hourly with start_hour/end_hour in the place's timezone plus part_of_day. " +
		"Daily rows are whole-day values, never present them as evening/morning values; if the result states a limitation, say so. Quote only numbers from the result, with its place, timezone, date range and units. If it reports not-found or failure, say so plainly — never invent weather numbers."
}

func (t *weatherTool) Definition() model.ToolDefinition {
	return model.ToolDefinition{
		Name:        t.Name(),
		Description: t.Description(),
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"place":       map[string]any{"type": "string", "description": "Place name/address the user named, e.g. \"Cumilla, Bangladesh\". Exactly one of place or lat+lon."},
				"lat":         map[string]any{"type": "number", "description": "Latitude -90..90, with lon, instead of place."},
				"lon":         map[string]any{"type": "number", "description": "Longitude -180..180, with lat, instead of place."},
				"start_date":  map[string]any{"type": "string", "description": "First forecast date YYYY-MM-DD in the place timezone. Optional: omitted defaults to today..tomorrow."},
				"end_date":    map[string]any{"type": "string", "description": "Last forecast date YYYY-MM-DD, inclusive. Optional with start_date; a week is all 7 days."},
				"granularity": map[string]any{"type": "string", "enum": []string{"current", "daily", "hourly"}, "description": "Default daily. Part-of-day asks use hourly."},
				"start_hour":  map[string]any{"type": "integer", "description": "Hourly only: first local hour 0..23 of the part-of-day window (evening e.g. 18)."},
				"end_hour":    map[string]any{"type": "integer", "description": "Hourly only: last local hour 0..23, inclusive (evening e.g. 21)."},
				"part_of_day": map[string]any{"type": "string", "description": "Optional label you derived, e.g. \"evening\"; daily data for it is returned with an explicit limitation."},
				"timezone":    map[string]any{"type": "string", "description": "IANA timezone, e.g. \"Asia/Dhaka\". Default \"auto\" (resolved from coordinates, stated in the result)."},
				"units":       map[string]any{"type": "string", "enum": []string{"metric", "imperial"}, "description": "Default metric (°C, mm, km/h); imperial is °F, inch, mph."},
			},
		},
	}
}

type weatherArgs struct {
	Place       string   `json:"place,omitempty"`
	Lat         *float64 `json:"lat,omitempty"`
	Lon         *float64 `json:"lon,omitempty"`
	StartDate   string   `json:"start_date,omitempty"`
	EndDate     string   `json:"end_date,omitempty"`
	Granularity string   `json:"granularity,omitempty"`
	StartHour   *int     `json:"start_hour,omitempty"`
	EndHour     *int     `json:"end_hour,omitempty"`
	PartOfDay   string   `json:"part_of_day,omitempty"`
	Timezone    string   `json:"timezone,omitempty"`
	Units       string   `json:"units,omitempty"`
}

func weatherInvalid(format string, args ...any) error {
	return &ToolError{Tool: "weather", Kind: "invalid_args", Err: fmt.Errorf(format, args...)}
}

func weatherNoNumbers(format string, args ...any) error {
	return &ToolError{Tool: "weather", Kind: "execution",
		Err: fmt.Errorf(format+" — no forecast numbers; tell the user the weather lookup failed, do not invent weather", args...)}
}

// validateWeatherArgs checks the provider-proposed arguments
// deterministically (schema/bounds only, no language parsing) and
// returns the normalised request. It runs before any network call.
func validateWeatherArgs(a *weatherArgs) (start, end time.Time, err error) {
	return validateWeatherArgsAt(a, time.Now())
}

func validateWeatherArgsAt(a *weatherArgs, now time.Time) (start, end time.Time, err error) {
	a.Granularity = strings.ToLower(strings.TrimSpace(a.Granularity))
	if a.Granularity == "" {
		a.Granularity = "daily"
	}
	switch a.Granularity {
	case "current", "daily", "hourly":
	default:
		return start, end, weatherInvalid("granularity %q must be current, daily or hourly", a.Granularity)
	}
	a.Units = strings.ToLower(strings.TrimSpace(a.Units))
	if a.Units == "" {
		a.Units = "metric"
	}
	if a.Units != "metric" && a.Units != "imperial" {
		return start, end, weatherInvalid("units %q must be metric or imperial", a.Units)
	}
	a.Timezone = strings.TrimSpace(a.Timezone)
	if a.Timezone == "" {
		a.Timezone = "auto"
	}
	if a.Timezone != "auto" {
		if _, err := time.LoadLocation(a.Timezone); err != nil {
			return start, end, weatherInvalid("timezone %q is not an IANA timezone name", a.Timezone)
		}
	}
	hasPlace := strings.TrimSpace(a.Place) != ""
	hasCoords := a.Lat != nil || a.Lon != nil
	if hasPlace == hasCoords {
		return start, end, weatherInvalid("give exactly one of place or lat+lon; if the user named no place, ask which place instead of assuming one")
	}
	if hasPlace {
		place, err := validateLocationText("weather", "place", a.Place)
		if err != nil {
			return start, end, err
		}
		a.Place = place
	} else {
		if a.Lat == nil || a.Lon == nil {
			return start, end, weatherInvalid("lat and lon must be given together")
		}
		if !(coords{Lat: *a.Lat, Lon: *a.Lon}).valid() {
			return start, end, weatherInvalid("lat/lon out of range")
		}
	}
	if a.PartOfDay != "" {
		part, err := validateLocationText("weather", "part_of_day", a.PartOfDay)
		if err != nil {
			return start, end, err
		}
		if utf8.RuneCountInString(part) > 40 {
			return start, end, weatherInvalid("part_of_day is over 40 characters")
		}
		a.PartOfDay = part
	}
	if (a.StartHour == nil) != (a.EndHour == nil) {
		return start, end, weatherInvalid("start_hour and end_hour must be given together")
	}
	if a.StartHour != nil {
		if a.Granularity != "hourly" {
			return start, end, weatherInvalid("start_hour/end_hour need granularity hourly; daily rows are whole-day values")
		}
		if *a.StartHour < 0 || *a.StartHour > 23 || *a.EndHour < 0 || *a.EndHour > 23 || *a.StartHour > *a.EndHour {
			return start, end, weatherInvalid("hour window must satisfy 0 <= start_hour <= end_hour <= 23")
		}
	}
	a.StartDate, a.EndDate = strings.TrimSpace(a.StartDate), strings.TrimSpace(a.EndDate)
	if a.Granularity == "current" {
		if a.StartDate != "" || a.EndDate != "" {
			return start, end, weatherInvalid("current weather takes no start_date/end_date; use daily or hourly for a date range")
		}
		return start, end, nil
	}
	if a.StartDate == "" && a.EndDate == "" {
		// Omitted range defaults to today..tomorrow in the place
		// timezone (server local when "auto"): a follow-up like
		// "tomorrow there?" must not fail-loop on missing dates.
		// The result states the range explicitly.
		loc := time.Local
		if a.Timezone != "auto" {
			if l, lerr := time.LoadLocation(a.Timezone); lerr == nil {
				loc = l
			}
		}
		today := now.In(loc)
		a.StartDate = today.Format("2006-01-02")
		a.EndDate = today.AddDate(0, 0, 1).Format("2006-01-02")
	} else if a.StartDate == "" {
		a.StartDate = a.EndDate
	} else if a.EndDate == "" {
		a.EndDate = a.StartDate
	}
	start, err = time.Parse("2006-01-02", a.StartDate)
	if err != nil {
		return start, end, weatherInvalid("start_date %q is not YYYY-MM-DD", a.StartDate)
	}
	end, err = time.Parse("2006-01-02", a.EndDate)
	if err != nil {
		return start, end, weatherInvalid("end_date %q is not YYYY-MM-DD", a.EndDate)
	}
	if end.Before(start) {
		return start, end, weatherInvalid("end_date %s is before start_date %s", a.EndDate, a.StartDate)
	}
	days := int(end.Sub(start).Hours()/24) + 1
	maxDays := 16
	if a.Granularity == "hourly" {
		maxDays = 3
	}
	if days > maxDays {
		return start, end, weatherInvalid("%s range of %d days exceeds the %d-day bound; ask for a narrower range", a.Granularity, days, maxDays)
	}
	return start, end, nil
}

type weatherResponse struct {
	Timezone         string            `json:"timezone"`
	UTCOffsetSeconds *int              `json:"utc_offset_seconds"`
	CurrentUnits     map[string]string `json:"current_units"`
	Current          *struct {
		Time                string   `json:"time"`
		Temperature         *float64 `json:"temperature_2m"`
		RelativeHumidity    *float64 `json:"relative_humidity_2m"`
		ApparentTemperature *float64 `json:"apparent_temperature"`
		Precipitation       *float64 `json:"precipitation"`
		WeatherCode         *float64 `json:"weather_code"`
		WindSpeed           *float64 `json:"wind_speed_10m"`
	} `json:"current"`
	DailyUnits map[string]string `json:"daily_units"`
	Daily      *struct {
		Time             []string   `json:"time"`
		WeatherCode      []*float64 `json:"weather_code"`
		TemperatureMax   []*float64 `json:"temperature_2m_max"`
		TemperatureMin   []*float64 `json:"temperature_2m_min"`
		PrecipitationSum []*float64 `json:"precipitation_sum"`
		PrecipProbMax    []*float64 `json:"precipitation_probability_max"`
		WindSpeedMax     []*float64 `json:"wind_speed_10m_max"`
	} `json:"daily"`
	HourlyUnits map[string]string `json:"hourly_units"`
	Hourly      *struct {
		Time          []string   `json:"time"`
		Temperature   []*float64 `json:"temperature_2m"`
		PrecipProb    []*float64 `json:"precipitation_probability"`
		Precipitation []*float64 `json:"precipitation"`
		WeatherCode   []*float64 `json:"weather_code"`
		WindSpeed     []*float64 `json:"wind_speed_10m"`
	} `json:"hourly"`
}

// weatherNumOK range-checks one source value; a nil (JSON null) or
// out-of-range value makes the whole payload unusable rather than
// letting a fabricated-looking number through.
func weatherNumOK(v *float64, lo, hi float64) bool {
	return v != nil && !math.IsNaN(*v) && !math.IsInf(*v, 0) && *v >= lo && *v <= hi
}

func weatherTempRange(units string) (float64, float64) {
	if units == "imperial" {
		return -130, 140
	}
	return -90, 60
}

func formatWeatherNum(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func formatUTCOffset(seconds int) string {
	sign := "+"
	if seconds < 0 {
		sign, seconds = "-", -seconds
	}
	out := fmt.Sprintf("UTC%s%02d:%02d", sign, seconds/3600, (seconds%3600)/60)
	if seconds%60 != 0 {
		out += fmt.Sprintf(":%02d", seconds%60)
	}
	return out
}

func (t *weatherTool) Execute(ctx context.Context, args json.RawMessage) (string, error) {
	var a weatherArgs
	if err := decodeArgs(t.Name(), args, &a); err != nil {
		return "", err
	}
	start, end, err := validateWeatherArgs(&a)
	if err != nil {
		return "", err
	}

	// Resolve the place through the location geocode seam; the
	// resolved name/address/coords are stated in the result so a
	// wrong match is visible, never silently substituted.
	var centre coords
	placeLine := ""
	geocoded := false
	if a.Place != "" {
		places, note, err := t.loc.geocode(ctx, a.Place, 1, false)
		if err != nil {
			if ctx.Err() != nil {
				return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: ctx.Err()}
			}
			return "", weatherNoNumbers("place lookup for %q failed: %s", a.Place, providerErrorText(err.Error(), 200))
		}
		if len(places) == 0 {
			return fmt.Sprintf("weather: place %q was not found by %s geocode — no forecast numbers. Ask for a fuller place name (area + city/country); do not substitute another city or invent weather.\n%s",
				a.Place, t.loc.provider.Name(), locationAttribution), nil
		}
		pl := places[0]
		centre, geocoded = pl.Coords, true
		placeLine = pl.Name
		if pl.Address != "" {
			placeLine += " — " + pl.Address
		}
		if note != "" {
			placeLine += " [" + providerFieldText(note, 120) + "]"
		}
		placeLine = fmt.Sprintf("place: %s [%s] (resolved via %s geocode from %q)", placeLine, centre, t.loc.provider.Name(), a.Place)
	} else {
		centre = coords{Lat: *a.Lat, Lon: *a.Lon}
		placeLine = fmt.Sprintf("place: coordinates %s (provider-supplied, not geocoded)", centre)
	}

	q := url.Values{
		"latitude":  {strconv.FormatFloat(centre.Lat, 'f', -1, 64)},
		"longitude": {strconv.FormatFloat(centre.Lon, 'f', -1, 64)},
		"timezone":  {a.Timezone},
	}
	if a.Units == "imperial" {
		q.Set("temperature_unit", "fahrenheit")
		q.Set("wind_speed_unit", "mph")
		q.Set("precipitation_unit", "inch")
	} else {
		q.Set("temperature_unit", "celsius")
		q.Set("wind_speed_unit", "kmh")
		q.Set("precipitation_unit", "mm")
	}
	switch a.Granularity {
	case "current":
		q.Set("current", "temperature_2m,relative_humidity_2m,apparent_temperature,precipitation,weather_code,wind_speed_10m")
	case "daily":
		q.Set("daily", "weather_code,temperature_2m_max,temperature_2m_min,precipitation_sum,precipitation_probability_max,wind_speed_10m_max")
		q.Set("start_date", a.StartDate)
		q.Set("end_date", a.EndDate)
	case "hourly":
		q.Set("hourly", "temperature_2m,precipitation_probability,precipitation,weather_code,wind_speed_10m")
		q.Set("start_date", a.StartDate)
		q.Set("end_date", a.EndDate)
	}

	fetchedAt := t.now().UTC().Format(time.RFC3339)
	data, err := t.fetchForecast(ctx, q)
	if err != nil {
		if ctx.Err() != nil {
			return "", &ToolError{Tool: t.Name(), Kind: "timeout", Err: ctx.Err()}
		}
		return "", weatherNoNumbers("Open-Meteo request failed: %s", providerErrorText(err.Error(), 200))
	}
	var resp weatherResponse
	if err := json.Unmarshal(data, &resp); err != nil {
		return "", weatherNoNumbers("Open-Meteo returned an unparseable response")
	}
	tz := providerFieldText(strings.TrimSpace(resp.Timezone), 80)
	if tz == "" || resp.UTCOffsetSeconds == nil {
		return "", weatherNoNumbers("Open-Meteo response lacks timezone/utc offset")
	}
	if a.Timezone != "auto" && tz != a.Timezone {
		return "", weatherNoNumbers("Open-Meteo answered in timezone %q, not the requested %q", tz, a.Timezone)
	}

	var b strings.Builder
	b.WriteString("weather via Open-Meteo\n")
	b.WriteString(placeLine + "\n")
	fmt.Fprintf(&b, "requested: granularity=%s units=%s timezone_requested=%s", a.Granularity, a.Units, a.Timezone)
	if a.Granularity != "current" {
		fmt.Fprintf(&b, " date_range=%s..%s", a.StartDate, a.EndDate)
	}
	if a.StartHour != nil {
		fmt.Fprintf(&b, " hours=%d..%d", *a.StartHour, *a.EndHour)
	}
	if a.PartOfDay != "" {
		fmt.Fprintf(&b, " part_of_day=%s", a.PartOfDay)
	}
	b.WriteString("\n")
	fmt.Fprintf(&b, "timezone: %s (%s)\n", tz, formatUTCOffset(*resp.UTCOffsetSeconds))
	fmt.Fprintf(&b, "source: Open-Meteo; fetched_at=%s (retrieval time, UTC)", fetchedAt)

	var limitations []string
	if a.PartOfDay != "" && a.Granularity == "daily" {
		limitations = append(limitations, fmt.Sprintf(
			"only daily data was requested for part_of_day=%s: the rows below are whole-day values, not %s-specific; re-call with granularity=hourly and an hour window for %s values",
			a.PartOfDay, a.PartOfDay, a.PartOfDay))
	}
	if a.PartOfDay != "" && a.Granularity == "current" {
		limitations = append(limitations, fmt.Sprintf(
			"current conditions are for the observation time below, not %s-specific", a.PartOfDay))
	}
	if a.PartOfDay != "" && a.Granularity == "hourly" && a.StartHour == nil {
		limitations = append(limitations, fmt.Sprintf(
			"hourly rows cover the full day(s), not filtered to part_of_day=%s; re-call with start_hour/end_hour for that window", a.PartOfDay))
	}

	unit := func(units map[string]string, key string) (string, bool) {
		u := providerFieldText(strings.TrimSpace(units[key]), 20)
		return u, u != ""
	}
	tempLo, tempHi := weatherTempRange(a.Units)

	switch a.Granularity {
	case "current":
		c := resp.Current
		if c == nil {
			return "", weatherNoNumbers("Open-Meteo response has no current conditions")
		}
		if _, err := time.Parse("2006-01-02T15:04", c.Time); err != nil {
			return "", weatherNoNumbers("Open-Meteo current time is malformed")
		}
		tempUnit, ok1 := unit(resp.CurrentUnits, "temperature_2m")
		humUnit, ok2 := unit(resp.CurrentUnits, "relative_humidity_2m")
		precipUnit, ok3 := unit(resp.CurrentUnits, "precipitation")
		windUnit, ok4 := unit(resp.CurrentUnits, "wind_speed_10m")
		if !ok1 || !ok2 || !ok3 || !ok4 ||
			!weatherNumOK(c.Temperature, tempLo, tempHi) ||
			!weatherNumOK(c.ApparentTemperature, tempLo, tempHi) ||
			!weatherNumOK(c.RelativeHumidity, 0, 100) ||
			!weatherNumOK(c.Precipitation, 0, 2000) ||
			!weatherNumOK(c.WindSpeed, 0, 500) ||
			!weatherNumOK(c.WeatherCode, 0, 99) {
			return "", weatherNoNumbers("Open-Meteo current conditions are incomplete or out of range")
		}
		fmt.Fprintf(&b, "; observation_time=%s %s\n", c.Time, tz)
		fmt.Fprintf(&b, "units: temperature %s; humidity %s; precipitation %s; wind %s\n", tempUnit, humUnit, precipUnit, windUnit)
		for _, l := range limitations {
			b.WriteString("limitation: " + l + "\n")
		}
		fmt.Fprintf(&b, "%s %s: %s %s, feels like %s %s, humidity %s %s, precipitation %s %s, wind %s %s, weather_code %s\n",
			c.Time, tz, formatWeatherNum(*c.Temperature), tempUnit,
			formatWeatherNum(*c.ApparentTemperature), tempUnit,
			formatWeatherNum(*c.RelativeHumidity), humUnit,
			formatWeatherNum(*c.Precipitation), precipUnit,
			formatWeatherNum(*c.WindSpeed), windUnit,
			formatWeatherNum(*c.WeatherCode))

	case "daily":
		d := resp.Daily
		if d == nil {
			return "", weatherNoNumbers("Open-Meteo response has no daily forecast")
		}
		n := len(d.Time)
		if len(d.WeatherCode) != n || len(d.TemperatureMax) != n || len(d.TemperatureMin) != n ||
			len(d.PrecipitationSum) != n || len(d.PrecipProbMax) != n || len(d.WindSpeedMax) != n {
			return "", weatherNoNumbers("Open-Meteo daily arrays are inconsistent")
		}
		tempUnit, ok1 := unit(resp.DailyUnits, "temperature_2m_max")
		precipUnit, ok2 := unit(resp.DailyUnits, "precipitation_sum")
		probUnit, ok3 := unit(resp.DailyUnits, "precipitation_probability_max")
		windUnit, ok4 := unit(resp.DailyUnits, "wind_speed_10m_max")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return "", weatherNoNumbers("Open-Meteo daily units are missing")
		}
		rows := map[string]string{}
		for i, date := range d.Time {
			if _, err := time.Parse("2006-01-02", date); err != nil ||
				!weatherNumOK(d.TemperatureMax[i], tempLo, tempHi) ||
				!weatherNumOK(d.TemperatureMin[i], tempLo, tempHi) ||
				!weatherNumOK(d.PrecipitationSum[i], 0, 2000) ||
				!weatherNumOK(d.PrecipProbMax[i], 0, 100) ||
				!weatherNumOK(d.WindSpeedMax[i], 0, 500) ||
				!weatherNumOK(d.WeatherCode[i], 0, 99) {
				return "", weatherNoNumbers("Open-Meteo daily row %q is incomplete or out of range", date)
			}
			rows[date] = fmt.Sprintf("%s: max %s %s, min %s %s, precipitation %s %s, precipitation probability max %s %s, wind max %s %s, weather_code %s",
				date, formatWeatherNum(*d.TemperatureMax[i]), tempUnit,
				formatWeatherNum(*d.TemperatureMin[i]), tempUnit,
				formatWeatherNum(*d.PrecipitationSum[i]), precipUnit,
				formatWeatherNum(*d.PrecipProbMax[i]), probUnit,
				formatWeatherNum(*d.WindSpeedMax[i]), windUnit,
				formatWeatherNum(*d.WeatherCode[i]))
		}
		var missing []string
		var lines []string
		for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
			date := day.Format("2006-01-02")
			if line, ok := rows[date]; ok {
				lines = append(lines, line)
			} else {
				missing = append(missing, date)
			}
		}
		if len(lines) == 0 {
			return "", weatherNoNumbers("Open-Meteo returned no daily rows for %s..%s", a.StartDate, a.EndDate)
		}
		if len(missing) > 0 {
			limitations = append(limitations, "source returned no daily row for "+strings.Join(missing, ", ")+"; those dates have no forecast numbers")
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "units: temperature %s; precipitation %s; probability %s; wind %s\n", tempUnit, precipUnit, probUnit, windUnit)
		for _, l := range limitations {
			b.WriteString("limitation: " + l + "\n")
		}
		b.WriteString("daily rows (whole-day values, " + tz + "):\n")
		b.WriteString(strings.Join(lines, "\n") + "\n")

	case "hourly":
		h := resp.Hourly
		if h == nil {
			return "", weatherNoNumbers("Open-Meteo response has no hourly forecast")
		}
		n := len(h.Time)
		if len(h.Temperature) != n || len(h.PrecipProb) != n || len(h.Precipitation) != n ||
			len(h.WeatherCode) != n || len(h.WindSpeed) != n {
			return "", weatherNoNumbers("Open-Meteo hourly arrays are inconsistent")
		}
		tempUnit, ok1 := unit(resp.HourlyUnits, "temperature_2m")
		probUnit, ok2 := unit(resp.HourlyUnits, "precipitation_probability")
		precipUnit, ok3 := unit(resp.HourlyUnits, "precipitation")
		windUnit, ok4 := unit(resp.HourlyUnits, "wind_speed_10m")
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return "", weatherNoNumbers("Open-Meteo hourly units are missing")
		}
		rows := map[string]string{}
		duplicates := 0
		for i, ts := range h.Time {
			when, err := time.Parse("2006-01-02T15:04", ts)
			if err != nil ||
				!weatherNumOK(h.Temperature[i], tempLo, tempHi) ||
				!weatherNumOK(h.PrecipProb[i], 0, 100) ||
				!weatherNumOK(h.Precipitation[i], 0, 2000) ||
				!weatherNumOK(h.WindSpeed[i], 0, 500) ||
				!weatherNumOK(h.WeatherCode[i], 0, 99) {
				return "", weatherNoNumbers("Open-Meteo hourly row %q is incomplete or out of range", ts)
			}
			date := when.Format("2006-01-02")
			if date < a.StartDate || date > a.EndDate {
				continue
			}
			if a.StartHour != nil && (when.Hour() < *a.StartHour || when.Hour() > *a.EndHour) {
				continue
			}
			if _, dup := rows[ts]; dup {
				duplicates++
				continue
			}
			rows[ts] = fmt.Sprintf("%s %s: %s %s, precipitation probability %s %s, precipitation %s %s, wind %s %s, weather_code %s",
				ts, tz, formatWeatherNum(*h.Temperature[i]), tempUnit,
				formatWeatherNum(*h.PrecipProb[i]), probUnit,
				formatWeatherNum(*h.Precipitation[i]), precipUnit,
				formatWeatherNum(*h.WindSpeed[i]), windUnit,
				formatWeatherNum(*h.WeatherCode[i]))
		}
		// Emit only the requested slots, in order: at most
		// 3 days x 24 hours, so duplicate source rows cannot
		// multiply output past the weather result cap, and any
		// requested hour the source omitted is named in a
		// limitation instead of silently absent.
		loHour, hiHour := 0, 23
		if a.StartHour != nil {
			loHour, hiHour = *a.StartHour, *a.EndHour
		}
		var lines, missing []string
		for day := start; !day.After(end); day = day.AddDate(0, 0, 1) {
			for hour := loHour; hour <= hiHour; hour++ {
				slot := fmt.Sprintf("%sT%02d:00", day.Format("2006-01-02"), hour)
				if line, ok := rows[slot]; ok {
					lines = append(lines, line)
				} else {
					missing = append(missing, slot)
				}
			}
		}
		if duplicates > 0 {
			limitations = append(limitations, fmt.Sprintf("source returned %d duplicate hourly row(s); duplicates ignored, each hour shown once", duplicates))
		}
		b.WriteString("\n")
		fmt.Fprintf(&b, "units: temperature %s; probability %s; precipitation %s; wind %s\n", tempUnit, probUnit, precipUnit, windUnit)
		if len(lines) == 0 {
			limitations = append(limitations, "source returned no hourly rows in the requested date/hour window; that window has no forecast numbers")
		} else if len(missing) > 0 {
			limitations = append(limitations, "source returned no hourly row for "+strings.Join(missing, ", ")+"; those hours have no forecast numbers")
		}
		for _, l := range limitations {
			b.WriteString("limitation: " + l + "\n")
		}
		if len(lines) > 0 {
			b.WriteString("hourly rows (" + tz + "):\n")
			b.WriteString(strings.Join(lines, "\n") + "\n")
		}
	}

	if geocoded {
		b.WriteString(locationAttribution + "\n")
	}
	b.WriteString("Quote only the numbers above, with the place, timezone, date range and units stated; do not add weather numbers from memory.")
	return b.String(), nil
}
