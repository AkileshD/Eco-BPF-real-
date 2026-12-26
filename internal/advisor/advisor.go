// Package advisor asks a language model for a version of a function that needs less energy
// (S40). It reads files and talks to the model, nothing more. The answer is a patch that
// nobody has checked, so internal/lab builds it and runs it in a sandbox.
package advisor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Question is the first message to the model. profile says where the energy goes, and can be
// empty.
func (t Target) Question(profile string) string {
	var q strings.Builder
	fmt.Fprintf(&q, "You make Go programs use less energy: less work for the processor means less energy.\n\n")
	fmt.Fprintf(&q, "%s is a function of a web app. It runs for every request and uses a lot of energy. Rewrite it so that a request needs much less work and gets exactly the same answer.\n\n", t.Function)
	if profile != "" {
		q.WriteString(profile + "\n\n")
	}
	fmt.Fprintf(&q, "The file %s:\n\n```go\n%s\n```\n\n", t.File, strings.TrimSpace(t.Source))
	if t.Uses != "" {
		fmt.Fprintf(&q, "Other files of the package have this already. You can use it, but not change it:\n\n```go\n%s\n```\n\n", t.Uses)
	}
	q.WriteString(`Look for work that is done again for every request although its result stays the same, for results that are there already, and for work that nobody needs.

Rules:
- Keep the function's name, parameters and results, and the line //go:noinline above it.
- Use only what is shown here and Go's standard library.
- Requests run at the same time: protect everything that they share, also when you only read it.
- First say in one sentence what you change. Then give one block that starts with ` + "```go" + ` and has the import lines, the complete new function, and what you add or change in its file. Leave out what stays the same.`)
	return q.String()
}

// Again is the message after an answer that does not work.
func Again(problem string) string {
	return "This does not work:\n\n" + problem + "\n\nSay in one sentence what was wrong. Then give one block that starts with ```go and has the import lines and the complete corrected code."
}

// Patch turns an answer into a patch for the repository. An error says what is wrong with the
// answer.
func (t Target) Patch(ctx context.Context, answer string) ([]byte, error) {
	block, ok := code(answer)
	if !ok {
		return nil, errors.New("the answer has no block that starts with ```go and ends with ```")
	}
	source, err := t.merge(block)
	if err != nil {
		return nil, err
	}
	return diff(ctx, t.File, t.Source, source)
}

// code is the longest block of Go in an answer: some models show a small piece first.
func code(answer string) (string, bool) {
	var longest string
	for _, part := range strings.Split(answer, "```go\n")[1:] {
		if block, _, ok := strings.Cut(part, "\n```"); ok && len(block) > len(longest) {
			longest = block
		}
	}
	return longest + "\n", longest != ""
}

// diff is what `git diff` would say about the file.
func diff(ctx context.Context, file, old, new string) ([]byte, error) {
	if old == new {
		return nil, errors.New("the file is the same as before")
	}
	dir, err := os.MkdirTemp("", "ecobpf-advisor-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	for side, text := range map[string]string{"a": old, "b": new} {
		path := filepath.Join(dir, side, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			return nil, err
		}
	}
	git := exec.CommandContext(ctx, "git", "diff", "--no-index", "--no-prefix", "--no-color", "--no-ext-diff", "a", "b")
	git.Dir = dir
	git.Env = append(os.Environ(), "GIT_CEILING_DIRECTORIES="+filepath.Dir(dir))
	out, err := git.Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 { // there is a difference
		err = nil
	}
	return out, err
}
