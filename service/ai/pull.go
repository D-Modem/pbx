package ai

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The states of the models of a server (Status.Models).
const (
	ModelsUnknown = ""        // no download yet, or no_pull
	ModelsPulling = "pulling" // the download runs
	ModelsReady   = "ready"   // the server has the models
)

// pullClient sends the downloads. A download can take a long time: the
// context of Pull limits it.
var pullClient = &http.Client{}

// pullRetry is the time between two tries of a server whose download
// failed.
const pullRetry = 5 * time.Minute

// pullTimeout is the longest download of one server.
const pullTimeout = 2 * time.Hour

// Pull makes each server download the models of its tasks, in the
// background, until ctx ends. A server whose download fails gets a new
// try after 5 minutes, for example a server that starts after D-PBX.
//
// The downloads use the API of the server:
//
//   - asr and tts (Speaches): GET /v1/models/{model}; when the answer
//     is 404, POST /v1/models/{model}.
//   - llm (Ollama): POST /api/pull.
//
// A server with no download API (404 or 405 on the download, for
// example vLLM) is ready: it loads its model when it starts.
func (p *Pool) Pull(ctx context.Context) {
	for _, n := range p.nodes {
		go func() {
			for {
				n.models.Store(ModelsPulling)
				err := p.pullNode(ctx, n)
				if err == nil {
					n.models.Store(ModelsReady)
					return
				}
				if ctx.Err() != nil {
					return
				}
				n.models.Store("failed: " + err.Error())
				p.log.Warn("ai: the server did not download its models; a new try in 5 minutes", "server", n.srv.URL, "err", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(pullRetry):
				}
			}
		}()
	}
}

// pullNode downloads the models of the tasks of one server.
func (p *Pool) pullNode(ctx context.Context, n *node) error {
	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	var errs []error
	if n.does(TaskASR) {
		errs = append(errs, p.pullSpeaches(ctx, n, p.cfg.ASRModel))
	}
	if n.does(TaskTTS) && p.cfg.TTSModel != p.cfg.ASRModel {
		errs = append(errs, p.pullSpeaches(ctx, n, p.cfg.TTSModel))
	}
	if n.does(TaskLLM) && p.cfg.LLMModel != "" {
		errs = append(errs, p.pullOllama(ctx, n, p.cfg.LLMModel))
	}
	return errors.Join(errs...)
}

// pullSpeaches downloads a speech model with the API of Speaches. The
// model ID goes into the path as it is, with its "/".
func (p *Pool) pullSpeaches(ctx context.Context, n *node, model string) error {
	if openAIModel(model) {
		return nil // a cloud service has its models
	}
	addr := n.srv.URL + "/v1/models/" + model
	code, _, err := p.call(ctx, n, http.MethodGet, addr, nil)
	if err != nil || code == http.StatusOK {
		return err
	}
	if code != http.StatusNotFound {
		return nil // no model API: the server has its models
	}
	p.log.Info("ai: the server downloads a model", "server", n.srv.URL, "model", model)
	code, body, err := p.call(ctx, n, http.MethodPost, addr, nil)
	switch {
	case err != nil:
		return err
	case code == http.StatusOK || code == http.StatusCreated:
		p.log.Info("ai: the server has the model", "server", n.srv.URL, "model", model)
		return nil
	case code == http.StatusMethodNotAllowed:
		return nil
	}
	return fmt.Errorf("download %s: HTTP %d: %s", model, code, snippet(body))
}

// pullOllama downloads a language model with the API of Ollama.
func (p *Pool) pullOllama(ctx context.Context, n *node, model string) error {
	req, _ := json.Marshal(map[string]any{"model": model, "stream": false})
	p.log.Info("ai: the server downloads a model", "server", n.srv.URL, "model", model)
	code, body, err := p.call(ctx, n, http.MethodPost, n.srv.URL+"/api/pull", req)
	switch {
	case err != nil:
		return err
	case code == http.StatusNotFound || code == http.StatusMethodNotAllowed:
		return nil // not Ollama: the server loads its model when it starts
	case code != http.StatusOK:
		return fmt.Errorf("download %s: HTTP %d: %s", model, code, snippet(body))
	}
	var ans struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(body, &ans) == nil && ans.Status != "success" {
		return fmt.Errorf("download %s: %s", model, cmp.Or(ans.Error, ans.Status))
	}
	p.log.Info("ai: the server has the model", "server", n.srv.URL, "model", model)
	return nil
}

// call sends one request of a download and returns the status and the
// body.
func (p *Pool) call(ctx context.Context, n *node, method, addr string, body []byte) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, addr, r)
	if err != nil {
		return 0, nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if n.srv.Key != "" {
		req.Header.Set("Authorization", "Bearer "+n.srv.Key)
	}
	resp, err := pullClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, err
}

// openAIModel tells if a model is a model name of the OpenAI service,
// which needs no download.
func openAIModel(model string) bool {
	return !strings.Contains(model, "/") && (strings.HasPrefix(model, "whisper-") || strings.HasPrefix(model, "tts-") || strings.HasPrefix(model, "gpt-"))
}
