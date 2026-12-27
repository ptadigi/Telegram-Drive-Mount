//go:build linux

package trash

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func moveToTrash(path string) error {
	if _, err := exec.LookPath("gio"); err == nil {
		cmd := exec.Command("gio", "trash", "--", path)
		if out, err := cmd.CombinedOutput(); err == nil {
			return nil
		} else {
			fmt.Printf("gio trash fallback: %v %s\n", err, strings.TrimSpace(string(out)))
		}
	}
	return xdgTrash(path, os.Rename)
}

func xdgTrash(path string, rename func(string, string) error) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	trashDir := filepath.Join(home, ".local", "share", "Trash")
	filesDir := filepath.Join(trashDir, "files")
	infoDir := filepath.Join(trashDir, "info")
	if err := os.MkdirAll(filesDir, 0o700); err != nil {
		return err
	}
	if err := os.MkdirAll(infoDir, 0o700); err != nil {
		return err
	}
	base := filepath.Base(abs)
	target := filepath.Join(filesDir, base)
	suffix := 1
	for {
		if _, err := os.Stat(target); os.IsNotExist(err) {
			break
		}
		target = filepath.Join(filesDir, base+"."+strconv.Itoa(suffix))
		suffix++
	}
	infoFile := filepath.Join(infoDir, filepath.Base(target)+".trashinfo")
	content := fmt.Sprintf("[Trash Info]\nPath=%s\nDeletionDate=%s\n", abs, time.Now().Format("2006-01-02T15:04:05"))
	switch err := rename(abs, target); {
	case err == nil:
		return os.WriteFile(infoFile, []byte(content), 0o600)
	case errors.Is(err, syscall.EXDEV):
		return copyToTrash(abs, target, infoFile, content)
	default:
		return err
	}
}

// copyToTrash copies a regular file when the trash lives on another filesystem.
// The source stays in place until both the contents and restoration metadata are ready.
func copyToTrash(source, target, infoFile, content string) error {
	stat, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !stat.Mode().IsRegular() {
		return fmt.Errorf("cross-device trash only supports regular files: %w", syscall.EXDEV)
	}
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	opened, err := input.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(stat, opened) {
		return fmt.Errorf("trash source changed before it could be copied")
	}

	output, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(target)
		}
	}()
	_, copyErr := io.Copy(output, input)
	var modeErr error
	if copyErr == nil {
		modeErr = output.Chmod(stat.Mode().Perm())
	}
	if err := errors.Join(copyErr, modeErr, output.Close()); err != nil {
		return err
	}

	metadata, err := os.OpenFile(infoFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if !complete {
			_ = os.Remove(infoFile)
		}
	}()
	_, writeErr := io.WriteString(metadata, content)
	if err := errors.Join(writeErr, metadata.Close()); err != nil {
		return err
	}
	current, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if !os.SameFile(stat, current) || stat.Size() != current.Size() || !stat.ModTime().Equal(current.ModTime()) {
		return errors.New("trash source changed while it was being copied")
	}
	if err := os.Remove(source); err != nil {
		return err
	}
	complete = true
	return nil
}
