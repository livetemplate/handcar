package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/handcar/internal/plain"
	"github.com/livetemplate/handcar/internal/review"
	"github.com/livetemplate/handcar/internal/skills"
)

// runLearnRules is `handcar learn rules`: the built-in guide, with what the
// reviewer's learnings changed in it.
func runLearnRules(dir string, stdout io.Writer) error {
	changed := library.ChangedRules(library.LoadLearnings(dir), plain.Document)
	for _, r := range plain.Rules {
		text, note := r.Text, ""
		if t, ok := changed[r.ID]; ok {
			text, note = t, "  (changed by you)"
		}
		fmt.Fprintf(stdout, "%-20s %s%s\n", r.ID, text, note)
	}
	return nil
}

// runLearnCompared is `handcar learn compared`: what an agent found when it
// compared the rules copied from the old folder with the newer ones.
func runLearnCompared(dir string, args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("learn compared", flag.ContinueOnError)
	var same, clash repeated
	fs.Var(&same, "same", "repeatable: two rules that ask for the same, as `<keep>:<drop>`")
	fs.Var(&clash, "clash", "repeatable: two rules that disagree, as `<older>:<newer>`; the reviewer is asked")
	if err := parseInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q (flags only)", fs.Arg(0))
	}
	pairs := func(vals []string) (out [][2]string, err error) {
		for _, v := range vals {
			a, b, ok := strings.Cut(v, ":")
			if !ok || a == "" || b == "" {
				return nil, fmt.Errorf("%q is not two rule ids with a colon between them", v)
			}
			out = append(out, [2]string{a, b})
		}
		return out, nil
	}
	s, err := pairs(same)
	if err != nil {
		return err
	}
	c, err := pairs(clash)
	if err != nil {
		return err
	}
	if err := library.Compare(dir, s, c); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "compared: %d the same, %d for the reviewer to decide\n", len(s), len(c))
	return nil
}

// skillsEnv is where this process reads and writes generated skills.
func skillsEnv() (skills.Env, error) {
	lib := library.Dir()
	if lib == "" {
		return skills.Env{}, errors.New("no library folder")
	}
	home, err := skills.AgentHome()
	if err != nil {
		return skills.Env{}, err
	}
	return skills.Env{LibDir: lib, Home: home, NoPointers: review.AgentPointersOff(uiPrefsPath())}, nil
}

// syncLearnedSkills writes the skills and checks the accepted learnings make
// now, for a caller with no review server to do it.
func syncLearnedSkills() error {
	env, err := skillsEnv()
	if err != nil {
		return err
	}
	_, err = skills.Sync(env, library.LoadLearnings(env.LibDir))
	return err
}

// copyOldRules brings in, once, the rules the reviewer approved under the
// tool's old name (skills.CopyOld), and says so on w. It never stops a launch.
func copyOldRules(w io.Writer) {
	old := library.OldDir()
	if old == "" {
		return
	}
	if _, done := library.LoadCopied(library.Dir()); done {
		return
	}
	env, err := skillsEnv()
	if err != nil {
		return
	}
	c, done, err := skills.CopyOld(env, old)
	if err != nil {
		slog.Warn("copying the rules from the old folder failed", "from", old, "err", err)
		return
	}
	n := c.Approved(library.Dir())
	if !done || n == 0 {
		return
	}
	if err := syncLearnedSkills(); err != nil {
		slog.Warn("skills sync", "err", err)
	}
	fmt.Fprintf(w, "handcar: copied %d writing rules you approved before the rename, from %s. See them in Library → Learnings.\n", n, old)
}
