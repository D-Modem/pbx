package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"strings"
)

// Transcribe changes speech to text (POST /v1/audio/transcriptions).
//
//   - wavFile: the audio as a WAV file.
//   - lang: the language, for example "en"; "" lets the server find
//     it.
func (p *Pool) Transcribe(ctx context.Context, wavFile []byte, lang string) (string, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	fw.Write(wavFile)
	mw.WriteField("model", p.cfg.ASRModel)
	mw.WriteField("response_format", "text")
	if lang != "" {
		mw.WriteField("language", lang)
	}
	if err := mw.Close(); err != nil {
		return "", err
	}
	b, err := p.Do(ctx, Request{Task: TaskASR, Path: "/v1/audio/transcriptions", ContentType: mw.FormDataContentType(), Body: body.Bytes()})
	return string(b), err
}

// Speak changes text to speech (POST /v1/audio/speech). It returns a
// WAV file.
func (p *Pool) Speak(ctx context.Context, text string) ([]byte, error) {
	req, err := json.Marshal(map[string]string{
		"model": p.cfg.TTSModel, "voice": p.cfg.TTSVoice, "input": text, "response_format": "wav",
	})
	if err != nil {
		return nil, err
	}
	return p.Do(ctx, Request{Task: TaskTTS, Path: "/v1/audio/speech", ContentType: "application/json", Body: req})
}

// ErrNoModel tells that the configuration has no language model.
var ErrNoModel = errors.New("ai: no llm_model in the configuration")

// Chat asks the language model (POST /v1/chat/completions) and returns
// its answer.
//
//   - system: the instructions, for example "Summarize the call in
//     three sentences."
//   - user: the input, for example the transcript of a call.
func (p *Pool) Chat(ctx context.Context, system, user string) (string, error) {
	if p.cfg.LLMModel == "" {
		return "", ErrNoModel
	}
	type message struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	req, err := json.Marshal(struct {
		Model    string    `json:"model"`
		Messages []message `json:"messages"`
		Stream   bool      `json:"stream"`
	}{p.cfg.LLMModel, []message{{"system", system}, {"user", user}}, false})
	if err != nil {
		return "", err
	}
	b, err := p.Do(ctx, Request{Task: TaskLLM, Path: "/v1/chat/completions", ContentType: "application/json", Body: req})
	if err != nil {
		return "", err
	}
	var resp struct {
		Choices []struct {
			Message message `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		return "", fmt.Errorf("ai: chat answer: %w", err)
	}
	if len(resp.Choices) == 0 {
		return "", errors.New("ai: the chat answer has no choices")
	}
	return strings.TrimSpace(resp.Choices[0].Message.Content), nil
}
