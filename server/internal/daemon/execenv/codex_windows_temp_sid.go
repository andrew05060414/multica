package execenv

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Codex's unelevated Windows sandbox grants each writable root to a capability
// SID recorded in CODEX_HOME/cap_sid, and before spawning a command it adds that
// grant only if the root does not carry it yet. Every per-task home minted a new
// SID, so every task rewrote the ACL of every object under %TEMP% before its
// first command could run: about 1 ms per object, minutes on a large temp
// directory. Task homes therefore share one SID for the host temp directory.
// Each task could already write all of it, so this widens nothing; the
// workspace and read-only SIDs stay unique per task home.

// codexTempSIDDir holds the shared temp SIDs, one file per temp directory,
// under the shared Codex home.
const codexTempSIDDir = "multica-temp-sids"

var codexCapSIDPattern = regexp.MustCompile(`^S-1-5-21-\d+-\d+-\d+-\d+$`)

// codexCapSIDs is the cap_sid file format of Codex 0.178 (cap.rs).
type codexCapSIDs struct {
	Workspace          string            `json:"workspace"`
	Readonly           string            `json:"readonly"`
	WorkspaceByCwd     map[string]string `json:"workspace_by_cwd"`
	WritableRootByPath map[string]string `json:"writable_root_by_path"`
}

// seedCodexWindowsTempSIDs writes the cap_sid of a new task home so that Codex
// reuses the shared SID for each of tempDirs. An existing cap_sid is left alone:
// its grants are already on disk.
func seedCodexWindowsTempSIDs(codexHome, sharedHome string, tempDirs ...string) error {
	capFile := filepath.Join(codexHome, "cap_sid")
	if _, err := os.Lstat(capFile); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	roots := map[string]string{}
	for _, dir := range tempDirs {
		key, ok := codexPathKey(dir)
		if !ok {
			continue
		}
		sum := sha256.Sum256([]byte(key))
		sid, err := persistedCodexSID(filepath.Join(sharedHome, codexTempSIDDir, hex.EncodeToString(sum[:])))
		if err != nil {
			return err
		}
		roots[key] = sid
	}
	if len(roots) == 0 {
		return nil
	}
	caps := codexCapSIDs{WorkspaceByCwd: map[string]string{}, WritableRootByPath: roots}
	var err error
	if caps.Workspace, err = newCodexCapSID(); err != nil {
		return err
	}
	if caps.Readonly, err = newCodexCapSID(); err != nil {
		return err
	}
	data, err := json.Marshal(caps)
	if err != nil {
		return err
	}
	return os.WriteFile(capFile, data, 0o600)
}

// codexPathKey mirrors Codex's canonical_path_key. A key that does not match
// what Codex computes only means Codex mints its own SID, as it did before.
func codexPathKey(dir string) (string, bool) {
	if !filepath.IsAbs(dir) {
		return "", false
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", false
	}
	// Codex lowercases ASCII only.
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, filepath.ToSlash(resolved)), true
}

// persistedCodexSID returns the SID stored at path, creating it if missing. The
// first writer wins when tasks are prepared concurrently.
func persistedCodexSID(path string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err == nil {
		sid, sidErr := newCodexCapSID()
		if sidErr == nil {
			_, sidErr = f.WriteString(sid)
		}
		if closeErr := f.Close(); sidErr == nil {
			sidErr = closeErr
		}
		return sid, sidErr
	}
	if !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if sid := string(data); codexCapSIDPattern.MatchString(sid) {
		return sid, nil
	}
	return "", fmt.Errorf("invalid capability SID in %s", path)
}

func newCodexCapSID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	part := func(i int) uint32 { return binary.LittleEndian.Uint32(b[i:]) }
	return fmt.Sprintf("S-1-5-21-%d-%d-%d-%d", part(0), part(4), part(8), part(12)), nil
}
