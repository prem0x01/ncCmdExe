//go:build linux

package stream

import (
	"os"
	"testing"
)

func TestApprovalIsPrivateAndUsedOnce(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if got := takeApproval(); got != "" {
		t.Errorf("approval before any was saved: %q", got)
	}
	if err := saveApproval(""); err == nil {
		t.Error("saved an empty approval")
	}
	if err := saveApproval("token-1"); err != nil {
		t.Fatal(err)
	}
	path, _ := approvalFile()
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("file mode: %v, %v; want 0600", fi, err)
	}
	if got := takeApproval(); got != "token-1" {
		t.Errorf("approval = %q", got)
	}
	if got := takeApproval(); got != "" {
		t.Errorf("approval used twice: %q", got)
	}
}
