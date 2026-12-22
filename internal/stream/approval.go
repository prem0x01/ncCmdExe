package stream

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// approvalFile holds the token with which the desktop recognises an earlier
// screen-sharing approval. Deleting it makes the desktop ask again.
func approvalFile() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ncCmdExe", "screen-approval"), nil
}

// takeApproval returns the saved token, or "", and removes it.
func takeApproval() string {
	path, err := approvalFile()
	if err != nil {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	os.Remove(path) //nolint:errcheck
	return strings.TrimSpace(string(b))
}

// saveApproval stores the token for next time, readable by this user only.
func saveApproval(token string) error {
	if token == "" {
		return errors.New("the desktop did not offer to (tick \"remember\" in its dialog, if there is one)")
	}
	path, err := approvalFile()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(token), 0o600)
}
