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
	"regexp"
	"strconv"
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
	q.WriteString(`Rules:
- The new function starts with these two lines, because other files call it:
//go:noinline
` + t.Head + `
- Use only what is shown here and Go's standard library.
- Keep nothing from the database in memory after a request: it changes while the app runs, for example when a student checks in, and the next request must show that.
- Requests run at the same time: protect everything that they share, also when you only read it.

Answer in four steps:
1. Say in one sentence which work is done many times although once would do, such as a small question to the database for every row, or counting the same words again for every request.
2. Say in one sentence what can take its place, such as one question to the database that returns all rows at once, or a field shown above that has the result already.
3. Say in at most five short lines how the new code gets exactly the same answer that way.
4. Write it. Give one block that starts with ` + "```go" + ` and has the import lines and every function of the file that changes, each one complete.`)
	return q.String()
}

// Again is the message after an answer that does not work. folder has the patched copy, if the
// answer got that far.
func Again(problem, folder string) string {
	problem = quote(problem, folder)
	if len(problem) > 2000 {
		problem = problem[:2000] + " ..."
	}
	return "This does not work:\n\n" + problem + "\n\nSay in one sentence what was wrong. Then give one block that starts with ```go and has the import lines and the complete corrected code."
}

var place = regexp.MustCompile(`(?m)^.*?(` + app + `/\S+\.go):([0-9]+).*$`)

// quote adds the line of code to every place in an error: the model sees no line numbers.
func quote(problem, folder string) string {
	return place.ReplaceAllStringFunc(problem, func(said string) string {
		at := place.FindStringSubmatch(said)
		n, _ := strconv.Atoi(at[2])
		source, err := os.ReadFile(filepath.Join(folder, filepath.FromSlash(at[1])))
		lines := strings.Split(string(source), "\n")
		if err != nil || !filepath.IsLocal(at[1]) || n < 1 || n > len(lines) {
			return said
		}
		return said + "\n    in the line: " + strings.TrimSpace(lines[n-1])
	})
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
