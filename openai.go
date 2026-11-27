package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
)

type transcriptionAPI struct {
	client   *http.Client
	url, key string
	keywords []string
}

func (api transcriptionAPI) transcribe(ctx context.Context, header, pcm []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	fields := [][2]string{
		{"model", "gpt-transcribe"},
		{"languages[]", "ja"},
		{"prompt", "SHOWROOMの日本語の雑談配信。口語や俗語を含む。語句の確信が低いときは聞こえたまま［］内に記し、音を判別できない箇所は［聞き取り不能］と表記する。"},
	}
	for _, keyword := range api.keywords {
		fields = append(fields, [2]string{"keywords[]", keyword})
	}
	for _, field := range fields {
		if err := form.WriteField(field[0], field[1]); err != nil {
			return "", err
		}
	}
	file, err := form.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(file, io.MultiReader(bytes.NewReader(header), bytes.NewReader(pcm))); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodPost, api.url, &body)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+api.key)
	request.Header.Set("Content-Type", form.FormDataContentType())
	response, err := api.client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("OpenAI API が HTTP %d を返しました (request-id: %s)", response.StatusCode, response.Header.Get("x-request-id"))
	}
	var result struct {
		Text *string
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&result); err != nil {
		return "", fmt.Errorf("API 応答を読み込めません: %w", err)
	}
	if result.Text == nil {
		return "", fmt.Errorf("API 応答に text がありません")
	}
	return strings.TrimSpace(*result.Text), nil
}
