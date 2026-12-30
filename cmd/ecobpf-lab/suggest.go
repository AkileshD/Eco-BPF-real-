package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AkileshD/Eco-BPF-real-/demo/app/variant"
	"github.com/AkileshD/Eco-BPF-real-/internal/advisor"
	"github.com/AkileshD/Eco-BPF-real-/internal/api"
	"github.com/AkileshD/Eco-BPF-real-/internal/lab"
	"github.com/AkileshD/Eco-BPF-real-/internal/sandbox"
)

// suggestion lets a model write the patch (S40), and tries it out like any other one.
type suggestion struct {
	function string
	model    advisor.Model
	tries    int
	save     string // the file for the patch
	yes      bool   // send without asking

	in   *bufio.Reader
	talk io.Writer // for everything but the result
	say  func(string)
}

// errNotSent means that the user did not want to send the question.
var errNotSent = errors.New("nothing was sent")

// run asks the model, tries out what it suggests, and tells it what does not work. tried is
// false on a computer without a sandbox: then the patch is only saved.
func (s suggestion) run(ctx context.Context, w workshop, race lab.Race, src string) (res lab.Result, tried bool, err error) {
	target, err := advisor.Find(src, s.function)
	if err != nil {
		return res, false, err
	}
	race.Strict = true
	if err := w.copy(ctx, src); err != nil {
		return res, false, err
	}
	original, err := w.build(ctx, "original")
	profile, sandboxed := "", !errors.Is(err, sandbox.ErrUnsupported)
	if sandboxed {
		if err != nil {
			return res, false, err
		}
		lap, functions, err := race.Profile(ctx, original, 1000)
		if err != nil {
			return res, false, err
		}
		if !slices.ContainsFunc(functions, func(f api.Function) bool { return variant.Short(f.Function) == target.Function }) {
			s.say(target.Function + " used no energy here. If it did not run, pick its version with -versions and its pages with -mix")
		}
		profile = describe(target.Function, lap, functions)
	}

	chat := []advisor.Message{{Role: "user", Content: target.Question(profile)}}
	for try := 1; ; try++ {
		answer, err := s.ask(ctx, chat)
		if err != nil {
			return res, false, err
		}
		name := fmt.Sprintf("patched-%d", try)
		patch, problem := target.Patch(ctx, answer)
		if problem == nil {
			if err := os.WriteFile(s.save, patch, 0o644); err != nil {
				return res, false, err
			}
			s.say("the patch is in " + s.save)
			changed, err := w.patch(ctx, patch, name)
			if err != nil {
				return res, false, err
			}
			if sandboxed {
				res, err = w.compare(ctx, race, original, name)
			} else {
				err = lab.Compile(ctx, filepath.Join(w.dir, name), target.File)
			}
			var bad *lab.PatchError
			if !errors.As(err, &bad) {
				res.Changed = changed
				return res, sandboxed, err
			}
			problem = bad.Err
		}
		if err := ctx.Err(); err != nil {
			return res, false, err
		}
		s.say(fmt.Sprintf("suggestion %d of %d does not work: %v", try, s.tries, problem))
		if try == s.tries {
			return res, false, errors.New("the model found nothing that works, so there are no joules to compare")
		}
		chat = append(chat, advisor.Message{Role: "assistant", Content: answer}, advisor.Message{Role: "user", Content: advisor.Again(problem.Error(), filepath.Join(w.dir, name))})
	}
}

// ask shows the last message, sends the chat after a yes, and shows the answer.
func (s suggestion) ask(ctx context.Context, chat []advisor.Message) (string, error) {
	fmt.Fprintf(s.talk, "\n--- to %s ---\n%s\n--- end ---\n\n", s.model, chat[len(chat)-1].Content)
	if !s.yes {
		fmt.Fprint(s.talk, "Send this? [y/N] ")
		if a := strings.ToLower(strings.TrimSpace(s.line(ctx))); a != "y" && a != "yes" {
			return "", errNotSent
		}
	}
	s.say("waiting for the answer")
	answer, err := s.model.Ask(ctx, chat, s.talk)
	fmt.Fprint(s.talk, "\n\n")
	return answer, err
}

// line waits for a typed line. After Ctrl-C it is empty.
func (s suggestion) line(ctx context.Context) string {
	typed := make(chan string, 1)
	go func() {
		line, _ := s.in.ReadString('\n')
		typed <- line
	}()
	select {
	case line := <-typed:
		return line
	case <-ctx.Done():
		return ""
	}
}

// describe says where the energy of a request goes, for the model.
func describe(function string, lap lab.Lap, functions []api.Function) string {
	var out strings.Builder
	fmt.Fprintf(&out, "A request needs an estimated %.1f mJ. ", 1000*lap.JPerRequest)
	for _, f := range functions {
		if variant.Short(f.Function) == function {
			fmt.Fprintf(&out, "%.0f%% of it goes to %s and everything that it calls. ", f.TotalPct, function)
		}
	}
	out.WriteString("These functions use the most themselves:\n")
	for _, f := range functions[:min(len(functions), 8)] {
		fmt.Fprintf(&out, "- %.0f%% %s\n", f.SelfPct, variant.Short(f.Function))
	}
	return strings.TrimSpace(out.String())
}
