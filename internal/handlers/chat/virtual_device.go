// 9RouterX — source port and modifications by https://github.com/yanstd888/ — https://t.me/aiclub_id
package chat

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
)

// VirtualDeviceProfile holds deterministic hardware fingerprinting values for an account/connection.
//
// Each authenticated connection receives an isolated, deterministic hardware profile (machineId)
// and RFC 4122 v4 device UUID. This prevents Google's upstream telemetry from correlating multiple
// accounts to a single physical device footprint or flagging account rotations.
type VirtualDeviceProfile struct {
	MachineID  string `json:"machineId"`
	DeviceUUID string `json:"deviceUuid"`
}

// GetVirtualDeviceProfile derives deterministic 64-hex machineId and RFC 4122 v4 UUID from seed/connID.
func GetVirtualDeviceProfile(seed string) VirtualDeviceProfile {
	if seed == "" {
		seed = "antigravity:default:seed"
	}
	// MachineID = sha256("machine:" + seed)
	mHash := sha256.Sum256([]byte("machine:" + seed))
	machineID := hex.EncodeToString(mHash[:])

	// DeviceUUID = deterministic RFC 4122 UUID v4 from sha256("device-uuid:" + seed)
	uHash := sha256.Sum256([]byte("device-uuid:" + seed))
	b := uHash[:16]
	b[6] = (b[6] & 0x0f) | 0x40 // RFC 4122 version 4
	b[8] = (b[8] & 0x3f) | 0x80 // RFC 4122 variant
	deviceUUID := fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])

	return VirtualDeviceProfile{
		MachineID:  machineID,
		DeviceUUID: deviceUUID,
	}
}

var (
	tokenSanitizeRegex  = regexp.MustCompile(`ya29\.[a-zA-Z0-9_\-]+`)
	bearerSanitizeRegex = regexp.MustCompile(`(?i)Bearer\s+[a-zA-Z0-9_\-\.]+`)
	gocspxSanitizeRegex = regexp.MustCompile(`GOCSPX-[a-zA-Z0-9_\-]+`)
)

// SanitizeLogOutput sanitizes access tokens, client secrets, and sensitive bearer headers
// from logs and telemetry payloads to prevent credential leakage.
func SanitizeLogOutput(text string) string {
	if text == "" {
		return ""
	}
	text = tokenSanitizeRegex.ReplaceAllString(text, "ya29.***REDACTED***")
	text = bearerSanitizeRegex.ReplaceAllString(text, "Bearer ***REDACTED***")
	text = gocspxSanitizeRegex.ReplaceAllString(text, "GOCSPX-***REDACTED***")
	return text
}
