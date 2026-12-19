package debug

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// pprofform644: capProfileSeconds clamped only the URL query, but
// the stdlib pprof handlers read r.FormValue("seconds") and
// ParseForm puts POST/PUT/PATCH form-body values before query
// values, so a body `seconds` bypassed the 30s cap. NaN evaded
// both the cap (NaN > 30 is false) and the stdlib default
// (sec <= 0 is false). The handler must only ever see the clamped
// effective value.
func TestCapProfileSecondsFormBody644(t *testing.T) {
	cases := []struct {
		name, method, url, body, ctype, want string
	}{
		// Bypass shapes: body wins over absent/small/large query.
		{"post body only", "POST", "/debug/pprof/trace", "seconds=3600", "application/x-www-form-urlencoded", "30"},
		{"post body over small query", "POST", "/debug/pprof/trace?seconds=5", "seconds=3600", "application/x-www-form-urlencoded", "30"},
		{"post body over large query", "POST", "/debug/pprof/profile?seconds=3600", "seconds=3600", "application/x-www-form-urlencoded", "30"},
		{"put body only", "PUT", "/debug/pprof/trace", "seconds=3600", "application/x-www-form-urlencoded", "30"},
		{"patch body only", "PATCH", "/debug/pprof/trace", "seconds=31", "application/x-www-form-urlencoded", "30"},
		{"post body inf", "POST", "/debug/pprof/trace", "seconds=%2BInf", "application/x-www-form-urlencoded", "30"},
		// NaN: dropped so the stdlib default applies, either source.
		{"get query nan", "GET", "/debug/pprof/trace?seconds=NaN", "", "", ""},
		{"post body nan", "POST", "/debug/pprof/trace", "seconds=NaN", "application/x-www-form-urlencoded", ""},
		// Innocents pinned byte-identical.
		{"get query small", "GET", "/debug/pprof/profile?seconds=5", "", "", "5"},
		{"get query cap", "GET", "/debug/pprof/profile?seconds=30", "", "", "30"},
		{"get query large", "GET", "/debug/pprof/profile?seconds=3600", "", "", "30"},
		{"get query abc", "GET", "/debug/pprof/profile?seconds=abc", "", "", "abc"},
		{"get query zero", "GET", "/debug/pprof/profile?seconds=0", "", "", "0"},
		{"get query missing", "GET", "/debug/pprof/profile", "", "", ""},
		{"post body small preserved", "POST", "/debug/pprof/trace", "seconds=5", "application/x-www-form-urlencoded", "5"},
		{"post body small over query", "POST", "/debug/pprof/trace?seconds=9", "seconds=5", "application/x-www-form-urlencoded", "5"},
		{"post body abc preserved", "POST", "/debug/pprof/trace", "seconds=abc", "application/x-www-form-urlencoded", "abc"},
		{"post no seconds query kept", "POST", "/debug/pprof/trace?seconds=7", "other=1", "application/x-www-form-urlencoded", "7"},
		{"post empty body query kept", "POST", "/debug/pprof/trace?seconds=7", "", "application/x-www-form-urlencoded", "7"},
		// pproffix651 (Vega 44b2cd38): an empty form-body value
		// overrides the query (body precedence), so the handler
		// must see "" and the stdlib default applies — the query
		// value must not survive into the stripped clone.
		{"post empty body value over large query", "POST", "/debug/pprof/profile?seconds=3600", "seconds=", "application/x-www-form-urlencoded", ""},
		{"post bare body key over large query", "POST", "/debug/pprof/profile?seconds=3600", "seconds", "application/x-www-form-urlencoded", ""},
		{"post empty body value over small query", "POST", "/debug/pprof/trace?seconds=5", "seconds=", "application/x-www-form-urlencoded", ""},
		{"put empty body value over large query", "PUT", "/debug/pprof/profile?seconds=3600", "seconds=", "application/x-www-form-urlencoded", ""},
		{"post empty body value no query", "POST", "/debug/pprof/trace", "seconds=", "application/x-www-form-urlencoded", ""},
		{"post duplicate body empty first over large query", "POST", "/debug/pprof/profile?seconds=3600", "seconds=&seconds=3600", "application/x-www-form-urlencoded", ""},
		{"post duplicate body large first then empty", "POST", "/debug/pprof/profile?seconds=5", "seconds=3600&seconds=", "application/x-www-form-urlencoded", "30"},
		{"get query empty", "GET", "/debug/pprof/profile?seconds=", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got string
			recorder := func(w http.ResponseWriter, r *http.Request) {
				got = r.FormValue("seconds")
				w.WriteHeader(http.StatusOK)
			}
			var body *strings.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			} else {
				body = strings.NewReader("")
			}
			req := httptest.NewRequest(tc.method, tc.url, body)
			if tc.ctype != "" {
				req.Header.Set("Content-Type", tc.ctype)
			}
			rr := httptest.NewRecorder()
			capProfileSeconds(recorder).ServeHTTP(rr, req)
			if rr.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rr.Code)
			}
			if got != tc.want {
				t.Errorf("handler saw seconds=%q, want %q", got, tc.want)
			}
		})
	}
}

// Multipart form fields are also read by FormValue
// (ParseMultipartForm); they must not inject an uncapped seconds.
func TestCapProfileSecondsMultipart644(t *testing.T) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("seconds", "3600"); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	var got string
	recorder := func(w http.ResponseWriter, r *http.Request) {
		got = r.FormValue("seconds")
		w.WriteHeader(http.StatusOK)
	}
	req := httptest.NewRequest("POST", "/debug/pprof/trace?seconds=5", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr := httptest.NewRecorder()
	capProfileSeconds(recorder).ServeHTTP(rr, req)
	if got != "5" {
		t.Errorf("multipart: handler saw seconds=%q, want query %q", got, "5")
	}

	// No query: multipart is FormValue's third precedence tier and
	// must not supply an uncapped seconds either.
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	if err := mw.WriteField("seconds", "3600"); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	got = "unset"
	req = httptest.NewRequest("POST", "/debug/pprof/trace", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rr = httptest.NewRecorder()
	capProfileSeconds(recorder).ServeHTTP(rr, req)
	if got != "" {
		t.Errorf("multipart no-query: handler saw seconds=%q, want %q", got, "")
	}
}
