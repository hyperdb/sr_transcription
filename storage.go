package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type receipt struct {
	SourceHash string
	Text       string
}

func processVideo(ctx context.Context, cfg config, name string, api transcriptionAPI) error {
	source := filepath.Join(cfg.Input, name)
	target := filepath.Join(cfg.Processed, name)
	stem := name[:len(name)-len(filepath.Ext(name))]
	output := filepath.Join(cfg.Output, stem+".txt")
	pending := filepath.Join(cfg.Output, "."+stem+".sr-pending.json")

	digest, err := fileHash(source)
	if err != nil {
		return err
	}

	var saved receipt
	data, err := os.ReadFile(pending)
	switch {
	case err == nil:
		if err := json.Unmarshal(data, &saved); err != nil {
			return fmt.Errorf("再開情報が破損しています (%s): %w", pending, err)
		}
		if saved.SourceHash != digest {
			return fmt.Errorf("再開情報と入力動画が一致しません (%s)", pending)
		}
	case errors.Is(err, os.ErrNotExist):
		for _, path := range []string{output, target} {
			if _, err := os.Lstat(path); err == nil {
				return fmt.Errorf("同名ファイルが既にあります (%s)", path)
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		result, err := createTranscript(ctx, cfg, source, api)
		if err != nil {
			return err
		}
		saved = receipt{SourceHash: digest, Text: result}
		data, err = json.Marshal(saved)
		if err != nil {
			return err
		}
		if err := publish(pending, func(w io.Writer) error {
			_, err := w.Write(data)
			return err
		}); err != nil {
			return fmt.Errorf("再開情報の保存: %w", err)
		}
	default:
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := os.ReadFile(output)
	switch {
	case err == nil && string(current) != saved.Text:
		return fmt.Errorf("既存のテキストと処理結果が一致しません (%s)", output)
	case errors.Is(err, os.ErrNotExist):
		if err := publish(output, func(w io.Writer) error {
			_, err := io.WriteString(w, saved.Text)
			return err
		}); err != nil {
			return fmt.Errorf("テキストの保存: %w", err)
		}
	case err != nil:
		return err
	}

	if err := archive(source, target, digest); err != nil {
		return fmt.Errorf("動画の移動: %w", err)
	}
	if err := os.Remove(pending); err != nil {
		return fmt.Errorf("動画は移動済みですが再開情報を削除できません: %w", err)
	}
	return nil
}

func fileHash(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func publish(path string, write func(io.Writer) error) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".sr-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := write(temp); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return moveNew(temp.Name(), path)
}
