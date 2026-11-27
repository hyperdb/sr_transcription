package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"
)

type config struct {
	Input     string   `json:"input_dir"`
	Output    string   `json:"output_dir"`
	Processed string   `json:"processed_dir"`
	Keywords  []string `json:"keywords"`
	SilenceDB *float64 `json:"silence_db"`
}

func main() {
	settings := flag.String("config", "config.json", "設定ファイル")
	limit := flag.Int("limit", 0, "処理対象の最大ファイル数（0 は全件）")
	flag.Parse()
	log.SetFlags(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, *settings, *limit); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

func readConfig(path string) (config, error) {
	var cfg config
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return cfg, err
	}
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return cfg, err
	}
	for _, dir := range []*string{&cfg.Input, &cfg.Output, &cfg.Processed} {
		if strings.TrimSpace(*dir) == "" {
			return cfg, errors.New("input_dir、output_dir、processed_dir を設定してください")
		}
		if !filepath.IsAbs(*dir) {
			*dir = filepath.Join(base, *dir)
		}
		*dir = filepath.Clean(*dir)
	}
	if cfg.SilenceDB != nil && (*cfg.SilenceDB >= 0 || *cfg.SilenceDB < -100) {
		return cfg, errors.New("silence_db は -100 以上 0 未満にしてください")
	}
	for _, keyword := range cfg.Keywords {
		if strings.TrimSpace(keyword) == "" || strings.ContainsAny(keyword, "<>\r\n") {
			return cfg, fmt.Errorf("無効な用語 %q", keyword)
		}
	}
	return cfg, nil
}

func run(ctx context.Context, path string, limit int) error {
	if limit < 0 {
		return errors.New("-limit は 0 以上にしてください")
	}
	cfg, err := readConfig(path)
	if err != nil {
		return fmt.Errorf("設定: %w", err)
	}
	entries, err := os.ReadDir(cfg.Input)
	if err != nil {
		return fmt.Errorf("入力フォルダ: %w", err)
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.EqualFold(filepath.Ext(entry.Name()), ".mp4") {
			names = append(names, entry.Name())
		}
	}
	if len(names) == 0 {
		log.Print("対象の MP4 はありません。")
		return nil
	}
	if limit > 0 && len(names) > limit {
		names = names[:limit]
	}
	for _, dir := range []string{cfg.Output, cfg.Processed} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	input, err := os.Stat(cfg.Input)
	if err != nil {
		return err
	}
	output, err := os.Stat(cfg.Output)
	if err != nil {
		return err
	}
	processed, err := os.Stat(cfg.Processed)
	if err != nil {
		return err
	}
	if os.SameFile(input, output) || os.SameFile(input, processed) || os.SameFile(output, processed) {
		return errors.New("入力・出力・処理済みには別々のフォルダを指定してください")
	}

	lock, err := lockInput(cfg.Input)
	if err != nil {
		return fmt.Errorf("入力フォルダをロックできません: %w", err)
	}
	defer lock.Close()
	client := &http.Client{
		Timeout:       10 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	api := transcriptionAPI{
		client:   client,
		url:      "https://api.openai.com/v1/audio/transcriptions",
		key:      strings.TrimSpace(os.Getenv("OPENAI_API_KEY")),
		keywords: cfg.Keywords,
	}
	failures := 0
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		log.Printf("処理中 %s", name)
		if err := processVideo(ctx, cfg, name, api); err != nil {
			failures++
			log.Printf("失敗 %s — %v", name, err)
			continue
		}
		log.Printf("完了 %s", name)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if failures > 0 {
		return fmt.Errorf("%d 件中 %d 件が失敗しました", len(names), failures)
	}
	return nil
}

func createTranscript(ctx context.Context, cfg config, path string, api transcriptionAPI) (string, error) {
	if api.key == "" {
		return "", errors.New("OPENAI_API_KEY を設定してください")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		return "", fmt.Errorf("FFmpeg: %w", err)
	}
	return transcribeVideo(ctx, ffmpeg, cfg, path, api)
}
