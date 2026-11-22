// 9RouterX — legacy Node credential-vault compatibility.
//
// The Node build this port replaces sealed provider credentials with
// AES-256-GCM under a key derived from the machine id, and stored the result
// inline in providerConnections.data as
//
//	enc:v1:<iv_hex>:<tag_hex>:<ciphertext_hex>
//
// (src/lib/vault/credentialVault.js, commit 578ecb62). That format is not the
// Go vault's `sv1:` envelope: the Go port seals into dedicated columns with a
// per-row DEK wrapped under ROUTER_MASTER_KEY. An operator who upgrades in
// place therefore keeps 39-odd connections whose apiKey/accessToken are still
// Node envelopes, and every one of them is unreadable to the Go core — the
// request path treats the value as an opaque string and the upstream answers
// 401 with a body that names the key, not the seal.
//
// This file closes that gap by reproducing the Node derivation exactly:
//
//	key = sha256(machineID + "xrouter-credential-vault-salt-2026")   (no custom key)
//	key = sha256(customMasterKey)                                    (ROUTER_MASTER_KEY set)
//	AESGCM(key).Open(iv, ciphertext||tag)
//
// Decrypt is read-only on purpose. A successful open is reported so the
// caller can re-seal under the Go vault; nothing here writes a row.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// legacyPrefix is the marker the Node vault wrote ahead of a sealed value.
	legacyPrefix = "enc:v1:"
	// LegacyPrefix is the exported form, for callers that must decide whether a
	// payload is worth opening before paying for a key derivation.
	LegacyPrefix = legacyPrefix
	// legacySalt is VAULT_SALT from src/lib/vault/credentialVault.js. It is a
	// literal, not a secret: it only domain-separates the machine id.
	legacySalt = "xrouter-credential-vault-salt-2026"
	// legacyIVLen and legacyTagLen are the AES-GCM parameters the Node code
	// hardcoded (crypto.randomBytes(12), default 16-byte tag).
	legacyIVLen  = 12
	legacyTagLen = 16
)

// ErrLegacyNotSealed reports a value that is not a Node vault envelope, so the
// caller should use it verbatim.
var ErrLegacyNotSealed = errors.New("vault: value is not a legacy enc:v1 envelope")

// IsLegacySealed reports whether a stored value is still a Node vault
// envelope. Exported because the credential selector must skip — or, once this
// package can open it, accept — such a row without attempting a decrypt.
func IsLegacySealed(v string) bool {
	return strings.HasPrefix(v, legacyPrefix)
}

// LegacyKey derives the AES-256 key the Node vault used on this host.
//
// Two derivations exist and the order matters: a custom master key (the
// operator's ROUTER_MASTER_KEY, hashed with plain sha256 and no salt) wins over
// the machine-id path, exactly like setVaultMasterKey in the Node module. An
// install that never set the variable used the machine id, which the Node build
// persisted at <DATA_DIR>/machine-id.
//
// dataDir is the resolved DATA_DIR; an empty value falls back to the process
// working directory, which is what node-machine-id would have reported for a
// CLI started from the install root.
func LegacyKey(masterKey, dataDir string) ([]byte, error) {
	if trimmed := strings.TrimSpace(masterKey); trimmed != "" {
		sum := sha256.Sum256([]byte(trimmed))
		return sum[:], nil
	}
	machineID, err := readMachineID(dataDir)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(machineID + legacySalt))
	return sum[:], nil
}

// readMachineID loads the machine id the Node build wrote. node-machine-id
// reads the OS machine id, but this build persisted its own copy under
// DATA_DIR/machine-id (see internal/auth/clitoken.go), and that file is what
// the vault was sealed against — the CLI token and the vault share it.
func readMachineID(dataDir string) (string, error) {
	dir := dataDir
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		}
	}
	path := filepath.Join(dir, "machine-id")
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("vault: read machine id (%s): %w", path, err)
	}
	id := strings.TrimSpace(string(raw))
	if id == "" {
		return "", fmt.Errorf("vault: machine id file %s is empty", path)
	}
	return id, nil
}

// OpenLegacy decrypts one Node vault envelope with key.
//
// A value that is not an envelope returns ErrLegacyNotSealed so a caller
// walking a payload can tell "plaintext" from "corrupt" without string
// matching. A malformed or undecryptable envelope returns a descriptive error
// rather than the input: silently handing back ciphertext is how the original
// bug presented, and it cost a debugging session to notice.
func OpenLegacy(key []byte, stored string) (string, error) {
	if !IsLegacySealed(stored) {
		return "", ErrLegacyNotSealed
	}
	parts := strings.Split(stored, ":")
	// enc : v1 : iv : tag : ciphertext
	if len(parts) != 5 {
		return "", fmt.Errorf("vault: legacy envelope has %d fields, want 5", len(parts))
	}
	iv, err := hex.DecodeString(parts[2])
	if err != nil {
		return "", fmt.Errorf("vault: legacy iv: %w", err)
	}
	tag, err := hex.DecodeString(parts[3])
	if err != nil {
		return "", fmt.Errorf("vault: legacy tag: %w", err)
	}
	ct, err := hex.DecodeString(parts[4])
	if err != nil {
		return "", fmt.Errorf("vault: legacy ciphertext: %w", err)
	}
	if len(iv) != legacyIVLen {
		return "", fmt.Errorf("vault: legacy iv is %d bytes, want %d", len(iv), legacyIVLen)
	}
	if len(tag) != legacyTagLen {
		return "", fmt.Errorf("vault: legacy tag is %d bytes, want %d", len(tag), legacyTagLen)
	}
	if len(key) != 32 {
		return "", fmt.Errorf("vault: legacy key is %d bytes, want 32", len(key))
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("vault: legacy cipher: %w", err)
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, legacyIVLen)
	if err != nil {
		return "", fmt.Errorf("vault: legacy gcm: %w", err)
	}
	// Node's AES-GCM output is ciphertext||tag, which is also Go's layout for
	// Seal/Open, so the two can be concatenated without reordering.
	sealed := make([]byte, 0, len(ct)+len(tag))
	sealed = append(sealed, ct...)
	sealed = append(sealed, tag...)
	plain, err := gcm.Open(nil, iv, sealed, nil)
	if err != nil {
		return "", fmt.Errorf("vault: legacy open: %w", err)
	}
	return string(plain), nil
}

// OpenLegacyInPayload walks one decoded connection payload and replaces every
// legacy-sealed secret it can open, in place. It returns the names it opened so
// a caller can report or re-seal exactly those.
//
// The walk covers the top-level credential fields plus providerSpecificData,
// matching what the Node writer sealed: sealCredential was applied to a single
// credential string, and connectionsRepo ran it over apiKey/accessToken/
// refreshToken and the nested secret fields.
//
// A field that is already plaintext, absent, or not a string is left alone. A
// field that IS an envelope but will not open is left sealed and named in
// failed, so one bad row cannot hide the rest and the operator can see which
// credentials need re-authentication.
func OpenLegacyInPayload(key []byte, fields map[string]any) (opened, failed []string) {
	if len(key) != 32 || fields == nil {
		return nil, nil
	}
	for _, name := range legacySealedTopLevelFields {
		s, ok := fields[name].(string)
		if !ok || !IsLegacySealed(s) {
			continue
		}
		plain, err := OpenLegacy(key, s)
		if err != nil {
			failed = append(failed, name)
			continue
		}
		fields[name] = plain
		opened = append(opened, name)
	}
	if psd, ok := fields["providerSpecificData"].(map[string]any); ok {
		for _, name := range legacySealedNestedFields {
			s, ok := psd[name].(string)
			if !ok || !IsLegacySealed(s) {
				continue
			}
			plain, err := OpenLegacy(key, s)
			if err != nil {
				failed = append(failed, "providerSpecificData."+name)
				continue
			}
			psd[name] = plain
			opened = append(opened, "providerSpecificData."+name)
		}
	}
	return opened, failed
}

// legacySealedTopLevelFields are the top-level data keys the Node writer
// sealed. It mirrors slotFields in internal/db (the same credential names the
// Go vault knows), so the two vaults cover the same surface.
var legacySealedTopLevelFields = []string{
	"apiKey",
	"accessToken",
	"refreshToken",
	"idToken",
	"authToken",
	"cookie",
	"sessionKey",
	"password",
}

// legacySealedNestedFields are the providerSpecificData keys the Node writer
// sealed. Kept in step with providerSpecificSecretFields in internal/db.
var legacySealedNestedFields = []string{
	"consoleApiKey",
	"alibabaConsoleCookie",
	"alibabaConsoleSecToken",
	"xiaomiMimoConsoleCookie",
	"qwenCloudCookie",
	"qwenCloudSecToken",
	"volcConsoleCookie",
	"volcCsrfToken",
	"ollamaUsageCookie",
	"ollamaCloudUsageCookie",
	"accessToken",
	"refreshToken",
	"sessionKey",
	"cookie",
}
