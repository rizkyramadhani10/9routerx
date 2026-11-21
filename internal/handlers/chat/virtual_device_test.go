// 9RouterX — source port and modifications by https://github.com/yanstd888/ — https://t.me/aiclub_id
package chat

import (
	"regexp"
	"strings"
	"testing"
)

func TestVirtualDeviceProfile(t *testing.T) {
	uuidRegex := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

	p1 := GetVirtualDeviceProfile("conn-acc-1")
	p2 := GetVirtualDeviceProfile("conn-acc-1")
	p3 := GetVirtualDeviceProfile("conn-acc-2")

	if len(p1.MachineID) != 64 {
		t.Errorf("expected 64-char hex machineId, got %d chars: %s", len(p1.MachineID), p1.MachineID)
	}
	if !uuidRegex.MatchString(p1.DeviceUUID) {
		t.Errorf("deviceUuid does not match RFC 4122 v4 pattern: %s", p1.DeviceUUID)
	}

	// Deterministic for same connection
	if p1.MachineID != p2.MachineID {
		t.Errorf("machineId should be deterministic for same conn: %s vs %s", p1.MachineID, p2.MachineID)
	}
	if p1.DeviceUUID != p2.DeviceUUID {
		t.Errorf("deviceUuid should be deterministic for same conn: %s vs %s", p1.DeviceUUID, p2.DeviceUUID)
	}

	// Isolated for distinct connections
	if p1.MachineID == p3.MachineID {
		t.Errorf("machineId should differ across connections: %s", p1.MachineID)
	}
	if p1.DeviceUUID == p3.DeviceUUID {
		t.Errorf("deviceUuid should differ across connections: %s", p1.DeviceUUID)
	}
}

func TestSanitizeLogOutput(t *testing.T) {
	raw := "Error: ya29.a0AfH6SMDI8329-test Bearer test_token_xyz GOCSPX-abc123456789"
	sanitized := SanitizeLogOutput(raw)

	if strings.Contains(sanitized, "ya29.a0AfH6SMDI8329-test") {
		t.Errorf("access token not redacted: %s", sanitized)
	}
	if strings.Contains(sanitized, "Bearer test_token_xyz") {
		t.Errorf("bearer token not redacted: %s", sanitized)
	}
	if strings.Contains(sanitized, "GOCSPX-abc123456789") {
		t.Errorf("client secret not redacted: %s", sanitized)
	}

	if !strings.Contains(sanitized, "ya29.***REDACTED***") {
		t.Errorf("expected ya29 redaction marker: %s", sanitized)
	}
	if !strings.Contains(sanitized, "Bearer ***REDACTED***") {
		t.Errorf("expected Bearer redaction marker: %s", sanitized)
	}
	if !strings.Contains(sanitized, "GOCSPX-***REDACTED***") {
		t.Errorf("expected GOCSPX redaction marker: %s", sanitized)
	}
}
