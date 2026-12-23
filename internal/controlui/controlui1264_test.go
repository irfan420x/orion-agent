package controlui

import (
	"io"
	"net/http"
	"testing"
)

// controlui1264: the loopback Host guard (DNS-rebinding defence)
// must refuse trailing junk after a loopback name. isLoopbackHost
// used to ignore everything after ']' and everything after the
// last ':', so forged Hosts like "[::1]junk" and "localhost:evil"
// were served as if they named this machine.
func TestLoopbackHostTrailingJunkRefused1264(t *testing.T) {
	srv := startTestServer(t, func() {})
	getWithHost := func(host string) int {
		req, err := http.NewRequest(http.MethodGet, "http://"+srv.Addr+"/", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET with Host %q: %v", host, err)
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return resp.StatusCode
	}
	for _, host := range []string{
		"[::1]junk",                 // trailing junk after bracket
		"[::1]@evil.example",        // userinfo-shaped trailing junk
		"[::1]:evil",                // non-numeric port
		"[::1]:65536",               // out-of-range port
		"[::1]:",                    // empty port
		"localhost:evil",            // non-numeric port
		"localhost:",                // empty port
		"localhost:0",               // port zero
		"127.0.0.1:65536",           // out-of-range port
		"127.0.0.1:80junk",          // port with trailing junk
		"localhost:80@evil.example", // userinfo-shaped trailing junk
		"::1:8080",                  // unbracketed v6 with port is ambiguous junk
		"localhost.evil.example",    // suffix spoof (already refused, pin)
		"localhost.",                // trailing dot (already refused, pin)
		"127.0.0.1.evil.example",    // suffix spoof (already refused, pin)
	} {
		if code := getWithHost(host); code != http.StatusForbidden {
			t.Errorf("Host %q = %d, want 403", host, code)
		}
	}
	for _, host := range []string{
		"127.0.0.1",
		"127.0.0.1:8080",
		"localhost",
		"localhost:8080",
		"LOCALHOST:8080",
		"[::1]",
		"[::1]:8080",
	} {
		if code := getWithHost(host); code != http.StatusOK {
			t.Errorf("legit Host %q = %d, want 200", host, code)
		}
	}
}
