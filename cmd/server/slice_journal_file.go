package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

type journalFileAttrs struct {
	mode   os.FileMode
	uid    int
	gid    int
	owner  bool
	exists bool
}

func sliceJournalSHA256(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func journalAttrs(path string) (journalFileAttrs, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return journalFileAttrs{mode: 0o600}, nil
	}
	if err != nil {
		return journalFileAttrs{}, err
	}
	if !info.Mode().IsRegular() {
		return journalFileAttrs{}, fmt.Errorf("slice journal is not a regular file")
	}
	attrs := journalFileAttrs{mode: info.Mode().Perm(), exists: true}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return journalFileAttrs{}, fmt.Errorf("slice journal ownership is unavailable")
	}
	attrs.uid, attrs.gid, attrs.owner = int(stat.Uid), int(stat.Gid), true
	return attrs, nil
}

func applyJournalAttrs(path string, attrs journalFileAttrs) error {
	if attrs.owner {
		if err := os.Chown(path, attrs.uid, attrs.gid); err != nil {
			return fmt.Errorf("preserve slice journal ownership: %w", err)
		}
	}
	if err := os.Chmod(path, attrs.mode); err != nil {
		return fmt.Errorf("preserve slice journal permissions: %w", err)
	}
	return nil
}

func syncJournalDir(path string) error {
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func atomicWriteJournal(path string, data []byte, attrs journalFileAttrs) error {
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+"-")
	if err != nil {
		return err
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if _, err = temp.Write(data); err == nil {
		err = temp.Sync()
	}
	if err == nil {
		err = temp.Close()
	} else {
		_ = temp.Close()
	}
	if err != nil {
		return err
	}
	if err = applyJournalAttrs(tempPath, attrs); err != nil {
		return err
	}
	if err = os.Rename(tempPath, path); err != nil {
		return err
	}
	return syncJournalDir(path)
}

func backupSliceJournal(path string, data []byte, attrs journalFileAttrs) (string, error) {
	dir := filepath.Dir(path)
	pattern := filepath.Base(path) + ".recovery-*.bak"
	backup, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	name := backup.Name()
	remove := true
	defer func() {
		_ = backup.Close()
		if remove {
			_ = os.Remove(name)
		}
	}()
	if _, err = io.Copy(backup, bytes.NewReader(data)); err != nil {
		return "", err
	}
	if err = backup.Sync(); err != nil {
		return "", err
	}
	if err = backup.Close(); err != nil {
		return "", err
	}
	if err = applyJournalAttrs(name, attrs); err != nil {
		return "", err
	}
	readback, err := os.ReadFile(name)
	if err != nil || !bytes.Equal(readback, data) {
		return "", fmt.Errorf("slice journal backup readback failed: %v", err)
	}
	if err = syncJournalDir(path); err != nil {
		return "", err
	}
	remove = false
	return name, nil
}

func persistSliceJournal(path string, data []byte) error {
	attrs, err := journalAttrs(path)
	if err != nil {
		return err
	}
	if attrs.exists {
		previous, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err := atomicWriteJournal(path+".bak", previous, attrs); err != nil {
			return fmt.Errorf("backup previous slice journal: %w", err)
		}
	}
	return atomicWriteJournal(path, data, attrs)
}
