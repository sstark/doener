// Package llm asks a local Ollama model to choose between options.
package llm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"

	"github.com/sstark/doener/internal/record"
)

type Client struct {
	URL   string
	Model string
}

// Verdict is the model's choice. Choice is an index into the options, or -1.
type Verdict struct {
	Choice     int
	Confidence float64 // share of the votes
	Reason     string
	Votes      map[int]float64 // shares of all options that were chosen, -1 = none
}

const timeout = 5 * time.Minute

// chat sends one request and decodes the answer, which follows schema.
// Without a schema, out is a *string.
func (c *Client) chat(ctx context.Context, prompt string, images [][]byte, schema, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	msg := map[string]any{"role": "user", "content": prompt}
	if len(images) > 0 {
		msg["images"] = images // encoded as base64
	}
	request := map[string]any{
		"model": c.Model, "stream": false, "think": false,
		"messages": []any{msg},
		"options":  map[string]any{"temperature": 0, "num_ctx": 16384, "num_predict": 1000},
	}
	if schema != nil {
		request["format"] = schema
	}
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	if record.From(ctx) != nil {
		if len(images) > 0 { // their hashes are enough
			var hashes []string
			for _, img := range images {
				hashes = append(hashes, fmt.Sprintf("%x", sha256.Sum256(img)))
			}
			msg["images"] = hashes
		}
		shown, err := json.Marshal(request)
		if err != nil {
			return err
		}
		ctx = record.WithPrivate(ctx, shown, schema == nil) // without a schema, it is reading
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama: %s: %s", resp.Status, bytes.TrimSpace(b))
	}
	var res struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(b, &res); err != nil {
		return fmt.Errorf("ollama: %w", err)
	}
	if s, ok := out.(*string); ok && schema == nil {
		*s = res.Message.Content
		return nil
	}
	if err := json.Unmarshal([]byte(res.Message.Content), out); err != nil {
		return fmt.Errorf("ollama: unusable answer: %w", err)
	}
	return nil
}

// votes is how often a question is asked. A model that says it is 95 % sure is
// just as often wrong, but one that guesses doesn't come to the same answer
// when the options are shuffled. So the confidence is the share of votes.
const votes = 5

// Choose lets the model pick one of the options.
func (c *Client) Choose(ctx context.Context, task string, options []string, images [][]byte) (Verdict, error) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"reason": map[string]any{"type": "string", "maxLength": 500},
			"choice": map[string]any{"type": "integer", "minimum": 0, "maximum": len(options)},
		},
		"required": []string{"reason", "choice"},
	}
	count := map[int]int{}
	reasons := map[int]string{}
	rnd := rand.New(rand.NewPCG(1, 2)) // same question, same answer
	for range votes {
		order := rnd.Perm(len(options))
		var b strings.Builder
		b.WriteString(task + "\n\nOptions:\n")
		for i, o := range order {
			fmt.Fprintf(&b, "%d. %s\n", i+1, options[o])
		}
		b.WriteString(`
First write down in "reason" which concrete names, events or objects from the
material occur in which option; quote only what is really there. Then set
"choice" to the number of the option that fits best, or 0 if nothing in the
material points to any of them.`)
		var a struct {
			Reason string `json:"reason"`
			Choice int    `json:"choice"`
		}
		if err := c.chat(ctx, b.String(), images, schema, &a); err != nil {
			return Verdict{Choice: -1}, err
		}
		choice := -1
		if a.Choice >= 1 && a.Choice <= len(options) {
			choice = order[a.Choice-1]
		}
		count[choice]++
		reasons[choice] = strings.TrimSpace(a.Reason)
	}
	best := -1
	for i := range options {
		if count[i] > count[best] {
			best = i
		}
	}
	shares := map[int]float64{}
	for i, n := range count {
		shares[i] = float64(n) / votes
	}
	return Verdict{best, shares[best], reasons[best], shares}, nil
}

// withoutLoops cleans up what a model has read. On an almost empty picture it
// may repeat a line until it is stopped. Lines that come several times in a row
// are then not in the picture at all.
func withoutLoops(s string) string {
	var out strings.Builder
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := 0; i < len(lines); {
		n := i + 1
		for n < len(lines) && strings.TrimSpace(lines[n]) == strings.TrimSpace(lines[i]) {
			n++
		}
		if l := strings.TrimSpace(lines[i]); l != "" && n-i < 4 {
			out.WriteString(strings.Repeat(l+"\n", n-i))
		}
		i = n
	}
	return out.String()
}

// Read transcribes pictures of text.
func (c *Client) Read(ctx context.Context, images [][]byte) (string, error) {
	var b strings.Builder
	for _, img := range images {
		var s string
		if err := c.chat(ctx, "These are movie subtitles. Write down exactly the text you see, one subtitle per line, and nothing else.",
			[][]byte{img}, nil, &s); err != nil {
			return "", err
		}
		b.WriteString(withoutLoops(s))
	}
	return b.String(), nil
}

// Names writes down the people in pictures with credits. It isn't told whom to
// expect, as it would then see them.
func (c *Client) Names(ctx context.Context, images [][]byte) (string, error) {
	var b strings.Builder
	for _, img := range images {
		var s string
		if err := c.chat(ctx, "These are frames of a TV episode, some of them may have credits. Write down every name of a person that you can read, "+
			"one per line, exactly as written, and nothing else. If there is no text, answer with -.", [][]byte{img}, nil, &s); err != nil {
			return "", err
		}
		b.WriteString(withoutLoops(s))
	}
	return b.String(), nil
}

// Titles suggests what a cryptic volume label may stand for.
func (c *Client) Titles(ctx context.Context, clues string) ([]string, error) {
	schema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"titles": map[string]any{"type": "array", "maxItems": 3, "items": map[string]any{"type": "string"}},
		},
		"required": []string{"titles"},
	}
	var a struct {
		Titles []string `json:"titles"`
	}
	err := c.chat(ctx, `A DVD or Blu-ray has the following technical labels. Which movie or TV show is it?
Give up to three possible titles, most likely first, without year, season or
disc number. The label may be abbreviated or lack spaces. Return an empty list
if the label is generic and says nothing about the content.

`+clues, nil, schema, &a)
	return a.Titles, err
}

// Check tells whether the server is up and has the model.
func (c *Client) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	b, _ := json.Marshal(map[string]string{"model": c.Model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.URL, "/")+"/api/show", bytes.NewReader(b))
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return fmt.Errorf("model %s is missing (ollama pull %[1]s)", c.Model)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama: %s", resp.Status)
	}
	return nil
}
