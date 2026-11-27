package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

const (
	sampleRate      = 16000
	bytesPerSample  = 2
	maxChunkSamples = 300 * sampleRate
	silencePadding  = sampleRate / 4
)

type span struct {
	start, end int64
}

var silenceEvent = regexp.MustCompile("silence_(start|end): ([+-]?[0-9]+(?:[.][0-9]+)?(?:[eE][+-]?[0-9]+)?)")

func speechSpans(report []byte, total int64) []span {
	var speech []span
	var start, silenceStart int64
	inSilence := false
	for _, event := range silenceEvent.FindAllSubmatch(report, -1) {
		seconds, err := strconv.ParseFloat(string(event[2]), 64)
		if err != nil {
			continue
		}
		at := int64(seconds * sampleRate)
		at = max(0, min(total, at))
		if string(event[1]) == "start" {
			silenceStart, inSilence = at, true
			continue
		}
		if !inSilence {
			continue
		}
		end := min(total, silenceStart+silencePadding)
		if silenceStart > start && end > start {
			speech = append(speech, span{start, end})
		}
		start = max(end, at-silencePadding)
		if at >= total {
			start = total
		}
		inSilence = false
	}
	if inSilence {
		total = min(total, silenceStart+silencePadding)
		if silenceStart <= start {
			total = start
		}
	}
	if total > start {
		speech = append(speech, span{start, total})
	}
	return speech
}

func transcribeVideo(ctx context.Context, ffmpeg string, cfg config, path string, api transcriptionAPI) (string, error) {
	temp, err := os.MkdirTemp("", "sr-transcription-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	pcmPath := filepath.Join(temp, "audio.pcm")
	threshold := -45.0
	if cfg.SilenceDB != nil {
		threshold = *cfg.SilenceDB
	}
	filter := fmt.Sprintf("aresample=%d,aformat=sample_fmts=s16:channel_layouts=mono,silencedetect=n=%gdB:d=1", sampleRate, threshold)
	cmd := exec.CommandContext(ctx, ffmpeg, "-nostdin", "-hide_banner", "-nostats", "-xerror",
		"-i", path, "-map", "0:a:0", "-af", filter, "-c:a", "pcm_s16le", "-f", "s16le", pcmPath)
	report, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("音声抽出に失敗: %w\n%s", err, strings.TrimSpace(string(report)))
	}
	pcm, err := os.Open(pcmPath)
	if err != nil {
		return "", err
	}
	defer pcm.Close()
	info, err := pcm.Stat()
	if err != nil {
		return "", err
	}
	total := info.Size() / bytesPerSample
	if total == 0 {
		return "", fmt.Errorf("音声トラックにデータがありません")
	}

	var parts []string
	var audio bytes.Buffer
	var submitted, chunks int
	send := func() error {
		if audio.Len() == 0 {
			return nil
		}
		samples := audio.Len() / bytesPerSample
		chunks++
		log.Printf("  チャンク %d を送信 %.1f 秒", chunks, float64(samples)/sampleRate)
		result, err := api.transcribe(ctx, wavHeader(audio.Len()), audio.Bytes())
		if err != nil {
			return fmt.Errorf("チャンク %d: %w", chunks, err)
		}
		submitted += samples
		parts = append(parts, result)
		audio.Reset()
		return nil
	}

	for _, clip := range speechSpans(report, total) {
		// 長い無音で区切れる場合は、その境界をチャンクの末尾にする。
		if audio.Len()/bytesPerSample+int(clip.end-clip.start) > maxChunkSamples {
			if err := send(); err != nil {
				return "", err
			}
		}
		for clip.start < clip.end {
			end := min(clip.end, clip.start+maxChunkSamples)
			length := (end - clip.start) * bytesPerSample
			section := io.NewSectionReader(pcm, clip.start*bytesPerSample, length)
			if _, err := io.CopyN(&audio, section, length); err != nil {
				return "", err
			}
			clip.start = end
			if audio.Len() == maxChunkSamples*bytesPerSample {
				if err := send(); err != nil {
					return "", err
				}
			}
		}
	}
	if err := send(); err != nil {
		return "", err
	}
	log.Printf("  音声 %.1f 秒、送信済み %.1f 秒（%d 件）", float64(total)/sampleRate, float64(submitted)/sampleRate, chunks)
	return formatTranscript(parts), nil
}

func wavHeader(size int) []byte {
	header := []byte("RIFF\x00\x00\x00\x00WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00" +
		"\x00\x00\x00\x00\x00\x00\x00\x00\x02\x00\x10\x00data\x00\x00\x00\x00")
	binary.LittleEndian.PutUint32(header[4:], uint32(size+36))
	binary.LittleEndian.PutUint32(header[24:], sampleRate)
	binary.LittleEndian.PutUint32(header[28:], sampleRate*bytesPerSample)
	binary.LittleEndian.PutUint32(header[40:], uint32(size))
	return header
}

func formatTranscript(parts []string) string {
	var joined strings.Builder
	var previous rune
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		runes := []rune(part)
		if previous > 0 && previous < 128 && runes[0] < 128 && unicode.IsLetter(runes[0]) {
			joined.WriteByte(' ')
		}
		joined.WriteString(part)
		previous = runes[len(runes)-1]
	}

	var formatted, line strings.Builder
	pendingBreak, insideUncertain := false, false
	for _, char := range joined.String() {
		closing := strings.ContainsRune("。！？!?」』）】］〉》”’", char)
		if pendingBreak && !closing && !unicode.IsSpace(char) {
			formatted.WriteString(strings.TrimSpace(line.String()) + "\n")
			line.Reset()
			pendingBreak = false
		}
		if pendingBreak && unicode.IsSpace(char) {
			continue
		}
		line.WriteRune(char)
		if char == '［' {
			insideUncertain = true
		} else if char == '］' {
			insideUncertain = false
		} else if !insideUncertain && strings.ContainsRune("。！？!?", char) {
			pendingBreak = true
		}
	}
	if rest := strings.TrimSpace(line.String()); rest != "" {
		formatted.WriteString(rest + "\n")
	}
	return formatted.String()
}
