package messaging

import (
	"math"
	"testing"
	"time"
)

// discordhb634: the gateway Hello heartbeat_interval is
// server-controlled. Unclamped, a huge value overflowed
// time.Duration(ms)*time.Millisecond and wrapped negative, so the
// heartbeat timer fired immediately and the ACK check closed the
// gateway in a reconnect churn; a tiny value hammered heartbeats.
func TestClampDiscordHeartbeatInterval(t *testing.T) {
	cases := []struct {
		ms   int
		want time.Duration
	}{
		{41250, 41250 * time.Millisecond}, // Discord's real interval, untouched
		{1000, time.Second},
		{120000, 120 * time.Second},
		{1, time.Second},              // tiny: no heartbeat hammer
		{0, time.Second},              // defensive: caller rejects <= 0
		{-5, time.Second},             // defensive
		{86400000, 120 * time.Second}, // a day: zombie detection stays alive
		{math.MaxInt, 120 * time.Second},
	}
	for _, tc := range cases {
		if got := clampDiscordHeartbeatInterval(tc.ms); got != tc.want {
			t.Errorf("clampDiscordHeartbeatInterval(%d) = %v, want %v", tc.ms, got, tc.want)
		}
	}
}
