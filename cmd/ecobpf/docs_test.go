package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Every command that the docs, the Victus tasks and the scripts tell somebody to type has the
// flags that they give it.
func TestCommandsInTheDocs(t *testing.T) {
	command := regexp.MustCompile("ecobpf[a-z0-9-]* ([a-z]+)((?: [^ `|;&\n]+)*)")
	flag := regexp.MustCompile(`^-[a-z][a-z-]*`)
	usage, seen := map[string]string{}, 0 // what each command says about its flags
	for _, pattern := range []string{"*.md", "docs/*.md", "deploy/*", "victus/tasks/*.md", "scripts/*.sh", "scripts/*.py"} {
		files, _ := filepath.Glob("../../" + pattern)
		for _, file := range files {
			text, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range command.FindAllStringSubmatch(strings.ReplaceAll(string(text), "-n ecobpf", ""), -1) { // kubectl's namespace
				if _, known := usage[m[1]]; !known {
					_, usage[m[1]], _ = runCLI(m[1], "-h")
				}
				for _, word := range strings.Fields(m[2]) {
					if name := flag.FindString(word); name != "" {
						seen++
						if !regexp.MustCompile(`(?m)^  ` + name + `( |$)`).MatchString(usage[m[1]]) {
							t.Errorf("%s: %q: there is no %s", file, m[0], name)
						}
					}
				}
			}
		}
	}
	if seen < 100 {
		t.Errorf("found only %d flags, so this test no longer looks at the right places", seen)
	}
}
