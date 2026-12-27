package trash

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func crossDeviceRename(oldPath, newPath string) error {
	return &os.LinkError{Op: "rename", Old: oldPath, New: newPath, Err: syscall.EXDEV}
}

func TestXDGTrashCrossDevice(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(t.TempDir(), "report.txt")
	const original = "contents\x00of\nthe report"
	if err := os.WriteFile(path, []byte(original), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := xdgTrash(path, crossDeviceRename); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("source should have been removed, stat error = %v", err)
	}
	trash := filepath.Join(home, ".local", "share", "Trash")
	target := filepath.Join(trash, "files", "report.txt")
	data, err := os.ReadFile(target)
	if err != nil || string(data) != original {
		t.Fatalf("trash file = %q, %v", data, err)
	}
	stat, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := stat.Mode().Perm(); got != 0o640 {
		t.Fatalf("trash permissions = %o, want 640", got)
	}
	info, err := os.ReadFile(filepath.Join(trash, "info", "report.txt.trashinfo"))
	if err != nil || !strings.HasPrefix(string(info), "[Trash Info]\nPath="+path+"\nDeletionDate=") {
		t.Fatalf("trash info = %q, %v", info, err)
	}
}

func TestXDGTrashCrossDeviceRetainsSourceOnInfoError(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(t.TempDir(), "report.txt")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	trash := filepath.Join(home, ".local", "share", "Trash")
	if err := os.MkdirAll(filepath.Join(trash, "info", "report.txt.trashinfo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := xdgTrash(path, crossDeviceRename); err == nil {
		t.Fatal("expected an error writing the trash info")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatalf("source = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(trash, "files", "report.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("copied file should have been removed, stat error = %v", err)
	}
}
