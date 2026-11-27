package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func lockInput(dir string) (*os.File, error) {
	path := filepath.Join(dir, ".sr-transcription.lock")
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	const deleteAccess = 0x00010000
	const deleteOnClose = 0x04000000
	handle, err := syscall.CreateFile(name, syscall.GENERIC_WRITE|deleteAccess, 0, nil,
		syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL|deleteOnClose, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

func moveNew(source, target string) error {
	from, err := syscall.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	to, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	if err := syscall.MoveFile(from, to); err != nil {
		return &os.LinkError{Op: "move", Old: source, New: target, Err: err}
	}
	return nil
}

func archive(source, target, digest string) error {
	if _, err := os.Lstat(target); err == nil {
		// 別ドライブへのコピー後、入力側の削除だけが失敗した場合に再開する。
		archivedHash, err := fileHash(target)
		if err != nil {
			return err
		}
		if archivedHash != digest {
			return fmt.Errorf("同名の移動先が既にあります (%s)", target)
		}
		return os.Remove(source)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// 別ドライブではまず移動先フォルダ内でコピーを完成させる。
	if filepath.VolumeName(source) == filepath.VolumeName(target) {
		return moveNew(source, target)
	}
	if err := publish(target, func(w io.Writer) error {
		file, err := os.Open(source)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(w, file)
		return err
	}); err != nil {
		return err
	}
	return os.Remove(source)
}
