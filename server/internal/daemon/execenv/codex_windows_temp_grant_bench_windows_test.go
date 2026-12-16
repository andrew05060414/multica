package execenv

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// Offline reproduction of the start-up delay of Codex's unelevated Windows
// sandbox; no Codex binary involved. Before spawning a command, Codex 0.178
// makes sure each writable root carries an inheritable allow entry for that
// root's capability SID (acl.rs ensure_allow_write_aces). The SID is random per
// CODEX_HOME, so with a new home NTFS rewrites every object under %TEMP%.
//
//	MULTICA_TEST_ACL_OBJECTS=20000 go test ./internal/daemon/execenv -run TestCodexTempGrantCost -v
func TestCodexTempGrantCost(t *testing.T) {
	total, _ := strconv.Atoi(os.Getenv("MULTICA_TEST_ACL_OBJECTS"))
	if total <= 0 {
		t.Skip("set MULTICA_TEST_ACL_OBJECTS to the size of the synthetic temp tree")
	}
	for _, objects := range []int{total / 4, total} {
		root := filepath.Join(t.TempDir(), "temp")
		for i := 0; i < objects; i++ {
			dir := filepath.Join(root, fmt.Sprintf("d%04d", i/100))
			if i%100 == 0 {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%02d", i%100)), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		key, ok := codexPathKey(root)
		if !ok {
			t.Fatal("no key for synthetic temp dir")
		}
		run := func(name, sid string, wantRewrite bool) {
			started := time.Now()
			granted := grantCodexStyle(t, root, sid)
			elapsed := time.Since(started)
			t.Logf("objects=%d %-30s rewrote=%-5t took=%s (%.3f ms/object)", objects, name, granted, elapsed.Round(time.Millisecond), float64(elapsed.Microseconds())/1000/float64(objects))
			if granted != wantRewrite {
				t.Fatalf("%s: rewrote = %t, want %t", name, granted, wantRewrite)
			}
		}
		// Before: Codex mints a random SID in every new task home.
		for _, name := range []string{"before: task 1", "before: task 2"} {
			sid, err := newCodexCapSID()
			if err != nil {
				t.Fatal(err)
			}
			run(name, sid, true)
		}
		// After: the daemon seeds every new task home with one temp SID.
		shared := t.TempDir()
		for i, name := range []string{"after: task 1", "after: task 2", "after: task 3"} {
			home := t.TempDir()
			if err := seedCodexWindowsTempSIDs(home, shared, root); err != nil {
				t.Fatal(err)
			}
			run(name, readCapSIDs(t, home).WritableRootByPath[key], i == 0)
		}
	}
}

// grantCodexStyle mirrors Codex: skip when the root already allows the SID,
// otherwise add an inheritable write entry through a handle on the root.
func grantCodexStyle(t *testing.T, root, sidString string) bool {
	t.Helper()
	sd, err := windows.GetNamedSecurityInfo(root, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(sd.String(), sidString) {
		return false
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	sid, err := windows.StringToSid(sidString)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_READ | windows.GENERIC_WRITE | windows.GENERIC_EXECUTE,
		AccessMode:        windows.SET_ACCESS,
		Inheritance:       windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT,
		Trustee:           windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeValue: windows.TrusteeValueFromSID(sid)},
	}}, dacl)
	if err != nil {
		t.Fatal(err)
	}
	path, err := windows.UTF16PtrFromString(root)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.READ_CONTROL|windows.WRITE_DAC, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(handle)
	if err := windows.SetSecurityInfo(handle, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, updated, nil); err != nil {
		t.Fatal(err)
	}
	return true
}
