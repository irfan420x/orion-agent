package tools

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// pageGuard parity (r340b): ranges Go refuses in BOTH modes
// (isPublicIP/ipAllowed: fec0::/10 site-local, 2002::/16 6to4,
// 2001::/32 Teredo, 2001:db8::/32 documentation, ff00::/8
// multicast) must also be refused by the in-page pageGuard —
// snapshot settles wait_ms with no interception, so a redirect
// during the wait to e.g. [2002:7f00:1::] (6to4-embedded
// 127.0.0.1) was judged by pageGuard alone and read. Executed
// for real in node, default and full-access (allowPrivatePage)
// script variants; innocent public 2001:/2606: and colon-free
// prefix lookalikes stay allowed.
func TestBrowserPageGuard340bParity(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed: cannot execute pageGuard")
	}
	cases := []struct {
		hostname string
		refused  bool
	}{
		{"[fec0::1]", true},               // site-local low
		{"[feff::1]", true},               // site-local high (fec0/10)
		{"[2002:7f00:1::]", true},         // 6to4-embedded 127.0.0.1
		{"[2001::1]", true},               // Teredo canonical compressed
		{"[2001:0:4136:e378::1]", true},   // Teredo canonical 2001:0:
		{"[2001:db8::1]", true},           // documentation
		{"[ff02::1]", true},               // multicast
		{"[2001:4860:4860::8888]", false}, // innocent public 2001:
		{"[2606:4700:4700::1111]", false}, // innocent public v6
		{"ff.example.com", false},         // colon-free lookalike
		{"fec.example.com", false},        // colon-free lookalike
	}
	hosts := make([]string, len(cases))
	for i, c := range cases {
		hosts[i] = c.hostname
	}
	hostsJSON, _ := json.Marshal(hosts)
	for _, full := range []bool{false, true} {
		script := browserPageGuardScript
		if full {
			script = strings.Replace(script,
				"const allowPrivatePage = false;",
				"const allowPrivatePage = true;", 1)
		}
		scriptJSON, _ := json.Marshal(script)
		harness := `const script = ` + string(scriptJSON) + `;
const hosts = ` + string(hostsJSON) + `;
const out = hosts.map(hostname => {
  const location = {href: "https://" + hostname + "/", protocol: "https:", hostname};
  const fn = new Function("location", "window", script + "; return pageGuard();");
  return fn(location, {});
});
console.log(JSON.stringify(out));`
		out, err := exec.Command(node, "-e", harness).CombinedOutput()
		if err != nil {
			t.Fatalf("full=%v execute pageGuard: %v\n%s", full, err, out)
		}
		var verdicts []string
		if err := json.Unmarshal(out, &verdicts); err != nil {
			t.Fatalf("full=%v decode: %v\n%s", full, err, out)
		}
		if len(verdicts) != len(cases) {
			t.Fatalf("full=%v verdicts=%d want %d", full, len(verdicts), len(cases))
		}
		for i, c := range cases {
			if got := verdicts[i] != ""; got != c.refused {
				t.Errorf("full=%v pageGuard(%s) refused=%v want %v", full, c.hostname, got, c.refused)
			}
		}
	}
}
