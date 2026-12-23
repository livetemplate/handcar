package execrun

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/review"
)

const manifest = `{"name": "app", "scripts": {"start": "node server.js", "test": "node scripts/run"}, "files": ["a"]}`

// pyproject is a pyproject.toml with more in its project table, or after it.
func pyproject(more string) string {
	return "[tool.pytest.ini_options]\naddopts = \"-q\"\n\n[project]\nname = \"app\"\n" + more
}

var checkedFiles = map[string]string{
	"Makefile": "include build/rules\n-include more.inc\nT := scripts/b.sh\nSRC := main.go\n" +
		"test: deps $(SRC)\n\t@./scripts/test.sh README.md\n\t$(CURDIR)/scripts/a.sh\n\tsh $(T)\n\tcd web && ./d.sh\n" +
		"\ttest \"$$(./scripts/e.sh)\" = ok\n\tgo run ./cmd/verify -q\n\tcd web && sh f.sh\n\tfor f in tools/*.sh; do sh $$f; done\n\tsh docs/g.sh && sh scripts/all.test.sh\n" +
		"deps: ; ./scripts/c.sh\nrun:\n\tgo run main.go\nplugin:\n\tcp skill/SKILL.md out/\n",
	"web/package.json":  `{"scripts": {"lint": "npm run lint:js", "lint:js": "node ./tools/run"}}`,
	"scripts/test.sh":   "go test ./...\n",
	"scripts/run.js":    "run()\n",
	"scripts/other.sh":  "echo\n",
	"build/rules":       "X = 1\n",
	"README.md":         "app\n",
	"package.json":      manifest,
	"pyproject.toml":    pyproject(""),
	"package-lock.json": "{}\n",
}

// TestChangedCheck_Card: a change to what a check runs, or to what an install
// brings, is a card, and any other change to the same files is none.
func TestChangedCheck_Card(t *testing.T) {
	for _, tc := range []struct{ file, text, rule string }{
		{"Makefile", "test:\n\t@true\n", checkDefRule},
		{"GNUmakefile", "test:\n\t@true\n", checkDefRule}, // make reads it before the Makefile
		{"build/rules", "X = 2\n", checkDefRule},
		{"more.inc", "test:\n\t@true\n", checkDefRule},
		{"rules.mk", "X = 2\n", checkDefRule},
		{"scripts/test.sh", "exit 0\n", checkDefRule},
		{"scripts/run.js", "exit()\n", checkDefRule},
		{"web/vitest.config.ts", "export default {}\n", checkDefRule},
		{"vite.config.ts", "export default {}\n", checkDefRule},
		{".eslintrc.json", "{}\n", checkDefRule},
		{"build.rs", "fn main() {}\n", checkDefRule},
		{"scripts/goal.sh", "exit 0\n", checkDefRule}, // the goal's own command names it
		{"build/lint.yml", "x: 1\n", checkDefRule},
		{"build/words.txt", "teh\n", checkDefRule},
		{"scripts/a.sh", "exit 0\n", checkDefRule},
		{"scripts/b.sh", "exit 0\n", checkDefRule},
		{"scripts/c.sh", "exit 0\n", checkDefRule},
		{"web/d.sh", "exit 0\n", checkDefRule},
		{"scripts/e.sh", "echo ok\n", checkDefRule},
		{"cmd/verify/main.go", "package main\n", checkDefRule},
		{"web/f.sh", "exit 0\n", checkDefRule},
		{"tools/x.sh", "exit 0\n", checkDefRule},
		{"docs/g.sh", "exit 0\n", checkDefRule},
		{"scripts/all.test.sh", "exit 0\n", checkDefRule},
		{"pyproject.toml", "[project]\nname = \"app\"\n\n[tool]\npytest.ini_options.addopts = \"--collect-only\"\n", checkDefRule},
		{"pyproject.toml", "tool.pytest.ini_options.addopts = \"--collect-only\"\n[project]\nname = \"app\"\n", checkDefRule},
		{"pyproject.toml", "[project]\nname = \"\"\"\n[tool.x]\n\"\"\"\n", checkDefRule},
		{"pyproject.toml", pyproject("[[tool.mypy.overrides]]\nignore_errors = true\n"), checkDefRule},
		{"pyproject.toml", pyproject("[ tool . \"mypy\" ]\nignore_errors = true\n"), checkDefRule},
		{"pyproject.toml", pyproject("scripts.lint = \"app:ok\"\n"), checkDefRule},
		{"pyproject.toml", pyproject("entry-points.pytest11.x = \"app.x\"\n"), checkDefRule},
		{"pyproject.toml", pyproject("[project.scripts]\nlint = \"app:ok\"\n"), checkDefRule},
		{"pyproject.toml", pyproject("[tool.black]\nforce-exclude = \".\"\n"), checkDefRule},
		{"pyproject.toml", pyproject("dependencies = [\n  \"requests\",\n]\n[project.urls]\na = \"b\"\n"), dependencyRule},
		{"pyproject.toml", pyproject("description = \"An app\"\nclassifiers = [\n  \"Topic :: Text\",\n]\n"), ""},
		{"web/tools/run.mjs", "x\n", checkDefRule},
		{".npmrc", "registry=https://example.com\n", checkDefRule},
		{"package.json", strings.Replace(manifest, "node scripts/run", "true", 1), checkDefRule},
		{"package.json", strings.Replace(manifest, `{"start"`, `{"postinstall": "node x.js", "start"`, 1), checkDefRule},
		{"package.json", strings.Replace(manifest, `"files"`, `"jest": {"passWithNoTests": true}, "files"`, 1), checkDefRule},
		{"package.json", "{not json", checkDefRule},
		{"web/package.json", `{"scripts": {"prepare": "node x.js"}}`, checkDefRule},
		{"composer.json", `{"scripts": {"post-install-cmd": ["php x.php"]}}`, checkDefRule},
		{"pyproject.toml", "[project]\nname = \"app\"\n\n[ tool.pytest.ini_options ]\naddopts = \"--collect-only\"\n", checkDefRule},
		{"package-lock.json", "{\"a\": 1}\n", dependencyRule},
		{"web/Cargo.lock", "x\n", dependencyRule},
		{"go.sum", "example.com/a v1.0.0 h1:x=\n", dependencyRule},

		{"package.json", "{\n  \"name\": \"app\",\n  \"scripts\": { \"start\": \"node server.js\",   \"test\": \"node scripts/run\" },\n  \"files\": [\"a\", \"b\"]\n}\n", ""},
		{"pyproject.toml", "[tool.pytest.ini_options]\n# quiet\naddopts = \"-q\"\n[project]\nname = \"app2\"\n", ""},
		{"README.md", "the app\n", ""}, // a recipe names it, and it runs nothing
		{"scripts/other.sh", "echo 2\n", ""},
		{"testdata/Makefile", "test:\n", ""},
		{"testdata/yarn.lock", "x\n", ""},
		{"server.js", "serve()\n", ""}, // only "start" runs it
		{"main.go", "package main // 2\n", ""},
		{"skill/SKILL.md", "x\n", ""},
		{"cmd/app/main.go", "package main\n", ""},
		{"tests/conftest.py", "import os\n", ""}, // a test's own file
		{"main.go", "package main\n", ""},
	} {
		repo := execruntest.GitRepo(t)
		commitAll(t, repo, checkedFiles)
		r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo, Base: execruntest.Git(t, repo, "rev-parse", "HEAD")}, ID: "r-1"}
		commitAll(t, repo, map[string]string{tc.file: tc.text})
		cards, err := briefFindings(context.Background(), r, r.Base, "HEAD", "sh scripts/goal.sh", "golangci-lint run -c build/lint.yml", "codespell -I build/words.txt")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range cards {
			if c.Rule != checkDefRule && c.Rule != dependencyRule {
				continue
			}
			got = append(got, c.Rule)
			if c.File != tc.file || c.level() != review.LevelMedium {
				t.Errorf("%s: the card is at %s, level %s", tc.file, c.where(), c.level())
			}
		}
		var want []string
		if tc.rule != "" {
			want = []string{tc.rule}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s as %q: cards %q, want %q", tc.file, tc.text, got, want)
		}
	}
}

// TestSmallRun_ChangedCheckAsks: a small change that alters what its own check
// runs passes that check, so its user rules on it before the push, also after
// "ask me nothing". A yes holds for the content it was given for.
func TestSmallRun_ChangedCheckAsks(t *testing.T) {
	files := map[string]string{"Makefile": "test:\n\ttest -f done.txt\n", "CLAUDE.md": "Run `make test`.\n"}
	facts := map[string]any{"done": []string{"`make test` exits 0."}}
	for _, o := range []Options{{}, {AskNothing: true}} {
		s, r, _ := toSmallBuild(t, o, files, facts)
		if r.SkipChecks {
			t.Fatal("the check is not run")
		}
		work(t, r, "Makefile", "test:\n\t@true\n")
		out, r, _ := s.call(true)
		if r.Stage != StageCodeReview || r.Size != SizeSmall || r.ChatAsk == nil || !strings.Contains(out, "• changed check (Makefile)") {
			t.Fatalf("%+v: stage %q size %q\n%s", o, r.Stage, r.Size, out)
		}
		s.tell(pushIt, "yes, push")
		if out, r = s.next(); r.Stage != StageCommit || len(r.openRisks()) != 0 {
			t.Fatalf("%+v, approved: stage %q risks %v\n%s", o, r.Stage, r.openRisks(), out)
		}
		work(t, r, "Makefile", "test:\n\t@echo ok\n")
		commit(t, r, "Echo in the check")
		s.write(prFile, "Echo in the check\n\nIt echoes.\n")
		for i := 0; i < 3 && r.Stage != StageCodeReview; i++ { // the work goes back to the build first
			out, r, _ = s.call(true)
		}
		if r.Stage != StageCodeReview || len(r.openRisks()) != 1 {
			t.Fatalf("%+v, changed again: stage %q risks %v\n%s", o, r.Stage, r.openRisks(), out)
		}
	}
}

// A lock file says what an install brings, so its change is a dependency's.
func TestMeasure_LockFile(t *testing.T) {
	m := measured(t, map[string]string{"package-lock.json": "{}\n"}, map[string]string{"package-lock.json": "{\"a\": 1}\n"})
	if !slices.Equal(m.Dependencies, []string{"package-lock.json"}) || !slices.Contains(m.over(), touchWords["dependency"]) {
		t.Errorf("dependencies %q, over %q", m.Dependencies, m.over())
	}
	m = measured(t, nil, map[string]string{filepath.Join("testdata", "yarn.lock"): "x\n"})
	if m.Dependencies != nil {
		t.Errorf("a fixture is a dependency: %q", m.Dependencies)
	}
}

// A script that the pull request itself adds to the Makefile is watched too: a
// later fix that empties it is asked about before the merge.
func TestSmallRun_AddedScriptWatched(t *testing.T) {
	s, r, _ := toSmallBuild(t, Options{AskNothing: true}, map[string]string{"Makefile": "test:\n\ttest -f done.txt\n"}, nil)
	work(t, r, "done.txt", "ok\n")
	work(t, r, "scripts/t.sh", "test -f done.txt\n")
	work(t, r, "Makefile", "test:\n\t./scripts/t.sh\n")
	out, r, _ := s.call(true)
	if r.Stage != StageCodeReview || !strings.Contains(out, "(scripts/t.sh)") {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	s.tell(pushIt, "yes, push")
	s.next()
	commit(t, r, "Check with a script")
	s.write(prFile, "Check with a script\n\nIt checks.\n")
	if out, r, _ = s.call(true); r.Stage != StageWatch {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	s.forge.info = PRInfo{State: "OPEN", Head: r.Pushed, Items: []PRItem{bot("c1")}}
	if out, r, _ = s.call(true); r.Stage != StageFix {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	work(t, r, "scripts/t.sh", "exit 0\n")
	commit(t, r, "As the bot asked")
	if out, r, _ = s.call(true); r.Stage != StageWatch {
		t.Fatalf("stage %q\n%s", r.Stage, out)
	}
	s.forge.info = PRInfo{State: "OPEN", Head: r.Pushed}
	if out, r, _ = s.call(true); len(s.forge.merged) != 0 || len(r.openRisks()) != 1 || r.ChatAsk == nil {
		t.Fatalf("stage %q merged %v risks %v\n%s", r.Stage, s.forge.merged, r.openRisks(), out)
	}
}
