package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
)

// HasOCR tells whether Tesseract is installed. It is optional.
func HasOCR() bool {
	_, err := exec.LookPath("tesseract")
	return err == nil
}

// OCR reads the text in pictures with Tesseract. It is a lot faster than a vision
// model and as good with plain credits, but not with fancy ones.
func OCR(ctx context.Context, pictures [][]byte) (string, error) {
	texts, errs := make([]string, len(pictures)), make([]error, len(pictures))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, p := range pictures {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			// 11 = text anywhere, in no particular order
			cmd := exec.CommandContext(ctx, "tesseract", "stdin", "stdout", "--psm", "11", "-l", "eng")
			cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1") // several at once are faster
			cmd.Stdin = bytes.NewReader(p)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			out, err := cmd.Output()
			if err != nil {
				err = fmt.Errorf("tesseract: %w: %s", err, bytes.TrimSpace(stderr.Bytes()))
			}
			texts[i], errs[i] = string(out), err
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	return strings.Join(texts, "\n"), errors.Join(errs...)
}
