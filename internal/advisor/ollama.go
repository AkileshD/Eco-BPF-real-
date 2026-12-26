package advisor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"syscall"

	"github.com/AkileshD/Eco-BPF-real-/internal/symbol"
)

// Message is one turn of a chat: Role is "user" or "assistant".
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Model is a language model.
type Model interface {
	// Ask returns the answer to the last message. It also writes it to words as it comes.
	Ask(ctx context.Context, chat []Message, words io.Writer) (string, error)
	String() string
}

// Ollama is a model that runs on this computer (https://ollama.com). It takes memory only
// while it answers.
type Ollama struct {
	URL  string // such as http://127.0.0.1:11434
	Name string // such as qwen2.5:7b
}

const (
	context8K = 8192 // tokens for the question and the answer. More takes more memory
	longest   = 3000 // tokens of an answer
)

func (o Ollama) String() string { return o.Name + " on " + o.URL }

// Ask implements Model.
func (o Ollama) Ask(ctx context.Context, chat []Message, words io.Writer) (string, error) {
	body, err := json.Marshal(map[string]any{
		"model": o.Name, "messages": chat,
		"keep_alive": 0, // unload the model right after the answer
		// The first answer is the most likely one. After a mistake, a little chance keeps the
		// model from saying the same again.
		"options": map[string]any{"temperature": min(0.3*float64(len(chat)/2), 0.9), "seed": 1, "num_ctx": context8K, "num_predict": longest},
	})
	if err != nil {
		return "", err
	}
	resp, err := o.call(ctx, http.MethodPost, "/api/chat", body)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var answer strings.Builder
	for d := json.NewDecoder(resp.Body); ; {
		var part struct {
			Message    Message `json:"message"`
			Done       bool    `json:"done"`
			DoneReason string  `json:"done_reason"`
			Error      string  `json:"error"`
		}
		if err := d.Decode(&part); err != nil {
			return "", fmt.Errorf("the model stopped in the middle of its answer: %w", err)
		}
		if part.Error != "" {
			return "", errors.New("ollama: " + symbol.Printable(part.Error))
		}
		answer.WriteString(part.Message.Content)
		io.WriteString(words, printable(part.Message.Content))
		if part.Done {
			if part.DoneReason == "length" {
				return answer.String(), errors.New("the answer is too long")
			}
			return answer.String(), nil
		}
	}
}

// call sends a request and turns the usual problems into advice.
func (o Ollama) call(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(o.URL, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if errors.Is(err, syscall.ECONNREFUSED) {
		return nil, fmt.Errorf("Ollama does not run on %s. Start it with: ollama serve", o.URL)
	}
	if err != nil || resp.StatusCode == http.StatusOK {
		return resp, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound && path == "/api/chat" {
		return nil, o.missing(ctx)
	}
	said, _ := io.ReadAll(io.LimitReader(resp.Body, 1000))
	return nil, fmt.Errorf("ollama: %s: %s", resp.Status, symbol.Printable(strings.TrimSpace(string(said))))
}

// missing says which models there are instead. We never download one: they take gigabytes.
func (o Ollama) missing(ctx context.Context) error {
	err := fmt.Errorf("the model %s is not on this computer, and ecobpf-lab downloads none", o.Name)
	resp, e := o.call(ctx, http.MethodGet, "/api/tags", nil)
	if e != nil {
		return err
	}
	defer resp.Body.Close()
	var tags struct {
		Models []struct {
			Name string `json:"name"`
			Size int64  `json:"size"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&tags) != nil || len(tags.Models) == 0 {
		return err
	}
	var names []string
	for _, m := range tags.Models {
		names = append(names, fmt.Sprintf("%s (%.1f GB)", symbol.Printable(m.Name), float64(m.Size)/1e9))
	}
	slices.Sort(names)
	return fmt.Errorf("%w. It has: %s", err, strings.Join(names, ", "))
}

// printable makes a text harmless for a terminal and keeps its lines.
func printable(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\t", "    "), "\n")
	for i := range lines {
		lines[i] = symbol.Printable(lines[i])
	}
	return strings.Join(lines, "\n")
}
