package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestResumeAfterArchiveFailure(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg is unavailable")
	}
	root := t.TempDir()
	cfg := config{
		Input:     filepath.Join(root, "入力"),
		Output:    filepath.Join(root, "出力"),
		Processed: filepath.Join(root, "完了"),
		Keywords:  []string{"配信者名"},
	}
	for _, dir := range []string{cfg.Input, cfg.Output, cfg.Processed} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	unlock, err := lockInput(cfg.Input)
	if err != nil {
		t.Fatal(err)
	}
	if other, err := lockInput(cfg.Input); err == nil {
		other.Close()
		t.Error("concurrent input lock was granted")
	}
	if err := unlock.Close(); err != nil {
		t.Fatal(err)
	}

	const name = "実験.MP4"
	source := filepath.Join(cfg.Input, name)
	target := filepath.Join(cfg.Processed, name)
	args := []string{
		"-nostdin", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=f=440:r=16000:d=2",
		"-af", "adelay=2000,apad", "-t", "6",
		"-c:a", "aac", source,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, ffmpeg, args...).CombinedOutput(); err != nil {
		t.Fatalf("FFmpeg fixture: %v: %s", err, out)
	}
	original, err := fileHash(source)
	if err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	transport := fakeTransport(func(r *http.Request) *http.Response {
		w := httptest.NewRecorder()
		requests.Add(1)
		file, _, err := r.FormFile("file")
		if err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return w.Result()
		}
		defer file.Close()
		data, err := io.ReadAll(file)
		if err != nil || len(data) < 44 || string(data[:4]) != "RIFF" {
			t.Errorf("invalid WAV: %v", err)
		} else {
			samples := binary.LittleEndian.Uint32(data[40:44]) / bytesPerSample
			if samples < 2*sampleRate || samples > 3*sampleRate || int(samples)*bytesPerSample != len(data)-44 {
				t.Errorf("unexpected WAV samples: %d", samples)
			}
		}
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer fake" ||
			r.FormValue("model") != "gpt-transcribe" || r.FormValue("languages[]") != "ja" ||
			r.FormValue("keywords[]") != "配信者名" {
			t.Error("unexpected transcription request")
		}
		if err := os.Mkdir(target, 0755); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, "{\"text\":\"こんにちは。『そうなの！？』［不明？］です。［聞き取り不能］\"}")
		return w.Result()
	})

	api := transcriptionAPI{client: &http.Client{Transport: transport}, url: "https://example.invalid", key: "fake", keywords: cfg.Keywords}
	if err := processVideo(context.Background(), cfg, name, api); err == nil {
		t.Fatal("expected archive failure")
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal(err)
	}
	result, err := os.ReadFile(filepath.Join(cfg.Output, "実験.txt"))
	if err != nil || string(result) != "こんにちは。\n『そうなの！？』\n［不明？］です。\n［聞き取り不能］\n" {
		t.Fatalf("transcript = %q, %v", result, err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := processVideo(context.Background(), cfg, name, transcriptionAPI{}); err != nil {
		t.Fatal(err)
	}
	if !os.IsNotExist(statError(source)) || !os.IsNotExist(statError(filepath.Join(cfg.Output, ".実験.sr-pending.json"))) {
		t.Fatal("source or pending file remains")
	}
	if digest, err := fileHash(target); digest != original || err != nil {
		t.Fatalf("archived file: %s, %v", digest, err)
	}
	if requests.Load() != 1 {
		t.Errorf("sent %d requests", requests.Load())
	}
}

func statError(path string) error {
	_, err := os.Stat(path)
	return err
}

type fakeTransport func(*http.Request) *http.Response

func (f fakeTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }
