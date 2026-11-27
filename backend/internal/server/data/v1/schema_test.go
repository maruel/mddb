// Tests that encoding/json/v2 reads the device-login audit rows released binaries wrote and rewrites their bytes.

package v1

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"reflect"
	"testing"
	"time"

	"github.com/gomodedev/gomode/devicelogin"
)

func TestDeviceLoginAudit(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 1, 10, 0, 0, 123456789, time.UTC)
	for name, want := range map[string]DeviceLoginAudit{
		"decision": {RequestID: "request", SessionID: "session", Kind: devicelogin.AuditDecision, Subject: "2", Approved: true, IP: "203.0.113.5", UserAgent: "Go Mode/1.0", RequestedAt: at, DecidedAt: at.Add(time.Second)},
		"pending":  {RequestID: "request", Kind: devicelogin.AuditIssuanceStarted, Subject: "2", RequestedAt: at, DecidedAt: at},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Released binaries wrote each device-login-audit.jsonl row with this encoding/json v1 call.
			line, err := json.Marshal(want)
			if err != nil {
				t.Fatal(err)
			}
			var got DeviceLoginAudit
			if err := jsonv2.Unmarshal(line, &got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("v2 read %+v, want %+v", got, want)
			}
			rewritten, err := jsonv2.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(rewritten, line) {
				t.Fatalf("v2 wrote %s\nv1 wrote %s", rewritten, line)
			}
		})
	}
}
