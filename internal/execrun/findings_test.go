package execrun

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/handcar/internal/execrun/execruntest"
	"github.com/livetemplate/handcar/internal/review"
)

// A match inside a string is text the test reads. Where that is not certain,
// the line keeps its card.
func TestQuoted(t *testing.T) {
	for _, c := range []struct {
		name, file, before, line string
		want                     bool
	}{
		{"a Go string", "a_test.go", "package a\n\n", `var s = "t.Skip(\"flaky\")"`, true},
		{"a Go raw string over lines", "a_test.go", "package a\n\nvar s = `\n", `	t.Skip("flaky")`, true},
		{"a raw string with carriage returns", "a_test.go", "package a\r\n\r\nvar s = `\r\n", "\tt.Skip()\r", true},
		{"a Go call", "a_test.go", "package a\n\nfunc TestA(t *testing.T) {\n", `	t.Skip("flaky")`, false},
		{"a Go call after a string", "a_test.go", "package a\n\nfunc TestA(t *testing.T) {\n", `	log("t.Skip("); t.Skip("flaky")`, false},
		{"a Go comment", "a_test.go", "package a\n\n", `// "t.Skip(x)"`, false},
		{"a Go file that is not Go", "a_test.go", "package a\n\nvar s = 'x\n", `var s = "t.Skip("`, false},
		{"a JavaScript string", "a.test.js", "", `const s = "it.skip('a')"`, true},
		{"a JavaScript string with an escape", "a.test.js", "", `const s = 'don\'t it.skip(1)'`, true},
		{"a JavaScript call", "a.test.js", "", `it.skip("a", () => {})`, false},
		{"a call between two strings", "a.test.js", "", `log("a"); it.skip("b")`, false},
		{"a string that does not close", "a.test.js", "", `const s = "it.skip(`, false},
		{"after a pattern with a quote", "a.test.js", "", `x = /"/; it.skip("a")`, false},
		{"after a comment with a quote", "a.test.js", "", `/* " */ it.skip("a")`, false},
		{"code in a template", "a.test.js", "", "const s = `${it.skip(1)}`", false},
		{"code after a template's end", "a.test.js", "x = `\n", "`; it.skip('a'); y = `", false},
		{"code after a docstring's end", "test_a.py", "\"\"\"\n", `"""; t.Skip("a")`, false},
		{"code after a string that goes on", "test_a.py", "x = \"abc \\\n", `def, "; t.Skip("x")`, false},
		{"after a comment that ends", "a.test.js", "/* we\n", `don't run it */ it.skip('a', () => {})`, false},
		{"after an apostrophe", "a.test.js", "", `<p>Don't</p>; it.skip('a')`, false},
		{"a string that runs code", "test_a.py", "", `x = f"{self.skip(1)}"`, false},
		{"a language with strings over lines", "a.test.rb", "", `s = "it.skip(1)"`, false},
	} {
		content := []byte(c.before + c.line + "\n" + map[bool]string{true: "`\n"}[strings.Count(c.before, "`") == 1])
		n := strings.Count(c.before, "\n") + 1
		if got := quoted(skipRE, c.file, content, n, c.line); got != c.want {
			t.Errorf("%s: quoted = %v", c.name, got)
		}
	}
}

func TestAsserts(t *testing.T) {
	for line, want := range map[string]bool{
		"assert.True(t, ok)":                            true,
		`waitFor(t, "the row", rows)`:                   true,
		"await waitFor(() => rows.length)":              true,
		"wait_until(lambda: done)":                      true,
		"chromedp.WaitVisible(sel),":                    true,
		"require_later := Eventually(done)":             true,
		"const row = await waitForElement(sel)":         true,
		"wg.Wait()":                                     false,
		"await page.waitForTimeout(500)":                false,
		"wait_seconds(5)":                               false,
		"x := waitForever":                              false,
		"func waitFor(t *testing.T, what string) {":     false,
		"def wait_for_row(page, timeout=5):":            false,
		"  async waitForRow(sel: string) {":             false,
		"  waitForRow(sel: string): Promise<void>;":     false,
		"async function waitForRow(sel, ms = 50) {":     false,
		"export default async function waitForRow(s) {": false,
		"func waitFor(t T) { x := 1; use(x) }":          false,
		"waitFor(t, func() bool {":                      true,
		"await waitFor(async () => {":                   true,
		"// waitFor(rows) was flaky":                    false,
		"# wait_for(x) dropped":                         false,
		"t.Log(\"waitFor(x) gone\")":                    false,
		"await page.waitFor(500)":                       false,
		"waitFor(time.Second)":                          false,
		"waitForDuration(d)":                            false,
		"await waitForPromises();":                      false,
		"await waitForNextTick(vm)":                     false,
		"await waitForAnimationFrame(w)":                false,
		"async function waitForRow(sel) {":              false,
		"time.Sleep(time.Second)":                       false,
	} {
		if got := asserts(line); got != want {
			t.Errorf("asserts(%q) = %v", line, got)
		}
	}
}

// findingRepo is a run on a repository with one test file, body, committed.
// The function it returns writes the file and gives the review's cards.
func findingRepo(t *testing.T, body string) (*Run, func(body string) []BriefCard) {
	t.Helper()
	repo := execruntest.GitRepo(t)
	put := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "a_test.go"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(body)
	execruntest.Git(t, repo, "add", ".")
	execruntest.Git(t, repo, "-c", "user.name=t", "-c", "user.email=t@e", "commit", "-qm", "base")
	r := &Run{RepoState: RepoState{Repo: repo, Worktree: repo, Base: execruntest.Git(t, repo, "rev-parse", "HEAD")}}
	d := Deps{Store: Store{Root: t.TempDir()}}
	return r, func(body string) []BriefCard {
		t.Helper()
		put(body)
		tree, err := workTree(context.Background(), filepath.Join(t.TempDir(), "i"), r)
		if err != nil {
			t.Fatal(err)
		}
		cards, err := d.cardsFor(context.Background(), r, tree, "")
		if err != nil {
			t.Fatal(err)
		}
		return cards
	}
}

// asked is the cards that stop the run.
func asked(r *Run, cards []BriefCard) []BriefCard {
	return slices.DeleteFunc(slices.Clone(cards), func(c BriefCard) bool { return c.informs() || r.BriefSettled[c.settled()] })
}

const findingTests = "package a\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestA(t *testing.T) {\n\tone()\n}\n\nfunc TestB(t *testing.T) {\n\ttwo()\n}\n"

// A yes to a skipped test holds while the lines around it stay: another part of
// the file can change. A change beside it asks again.
func TestFindings_YesHoldsForTheLinesSeen(t *testing.T) {
	r, cards := findingRepo(t, findingTests)
	skipped := strings.Replace(findingTests, "\tone()", "\tt.Skip(\"flaky\")\n\tone()", 1)
	got := asked(r, cards(skipped))
	if len(got) != 1 || got[0].Rule != "skipped test" {
		t.Fatalf("asked %+v", got)
	}
	r.settle(got[0])
	if got = asked(r, cards("// A new line on top.\n"+skipped+"\nfunc TestC(t *testing.T) {}\n")); len(got) != 0 {
		t.Errorf("a change elsewhere asked again: %+v", got)
	}
	if got = asked(r, cards(strings.Replace(skipped, "\tone()", "\tother()", 1))); len(got) != 1 {
		t.Errorf("a change beside the skip did not ask: %+v", got)
	}
	// One more skip asks about that one only, and lists the first as let stand.
	all := cards(strings.Replace(skipped, "\ttwo()", "\tt.Skip(\"slow\")\n\ttwo()", 1))
	if got = asked(r, all); len(got) != 1 || !strings.Contains(got[0].Key, "slow") {
		t.Errorf("one more skip asked %+v", got)
	}
	if !slices.ContainsFunc(flat(all), func(c BriefCard) bool { return strings.Contains(c.Key, "flaky") && c.Settled }) {
		t.Errorf("the first skip is not listed: %+v", all)
	}
}

// A yes covers the whole test: its condition, its indentation and its name. A
// file whose tests cannot be told apart is covered whole.
func TestAround(t *testing.T) {
	at := func(name, body, line string) string {
		t.Helper()
		n := slices.IndexFunc(strings.Split(body, "\n"), func(l string) bool { return strings.Contains(l, line) }) + 1
		return around(name, []byte(body), n, n)
	}
	goTest := "package a\n\n// A test.\nfunc TestA(t *testing.T) {\n\tif short() {\n\t\ta()\n\n\t\tb()\n\t\tc()\n\t\td()\n\t\tt.Skip()\n\t}\n}\n\nfunc TestB(t *testing.T) {}\n"
	py := "import a\n\n@mark\ndef test_a():\n    if no_gpu():\n        log()\n\n        skip()\n    run()\n\ndef test_b():\n    run()\n"
	js := "it('a title', () => {\n  skip()\n})\n\nit('b title', () => {})\n"
	for _, c := range []struct {
		name, file, body, old, new string
		same                       bool
	}{
		{"another function", "a_test.go", goTest, "TestB(t *testing.T) {}", "TestB(t *testing.T) { x() }", true},
		{"moved down", "a_test.go", goTest, "package a\n", "package a\n\nvar x = 1\n", true},
		{"the condition", "a_test.go", goTest, "short()", "true", false},
		{"the name", "a_test.go", goTest, "TestA", "TestC", false},
		{"the comment on it", "a_test.go", goTest, "A test.", "Another.", false},
		{"another Python test", "test_a.py", py, "test_b", "test_c", true},
		{"the Python condition", "test_a.py", py, "no_gpu", "any", false},
		{"the Python indentation", "test_a.py", py, "        skip()", "    skip()", false},
		{"a JavaScript test's title", "a.test.js", js, "a title", "another", false},
		{"another JavaScript test", "a.test.js", js, "b title", "another", true},
		{"the Python decorator", "test_a.py", py, "@mark", "@other", false},
	} {
		line := map[bool]string{true: "t.Skip()", false: "skip()"}[strings.HasSuffix(c.file, ".go")]
		before, after := at(c.file, c.body, line), at(c.file, strings.Replace(c.body, c.old, c.new, 1), line)
		if before == "" || after == "" || (before == after) != c.same {
			t.Errorf("%s: %q and %q", c.name, before, after)
		}
	}
	for name, got := range map[string]string{
		"Go that does not parse":       at("a_test.go", "package a\n\nfunc {\n\tt.Skip()\n", "t.Skip"),
		"a line in no function":        at("a_test.go", "package a\n\n// t.Skip()\n\nfunc a() {}\n", "t.Skip"),
		"text over several lines":      at("test_a.py", "def test_a():\n    x = \"\"\"\n\nb\n\"\"\"\n    skip()\n", "skip()"),
		"a helper":                     at("a_test.go", "package a\n\nfunc setup(t *testing.T) {\n\tt.Skip()\n}\n", "t.Skip"),
		"TestMain":                     at("a_test.go", "package a\n\nfunc TestMain(m *testing.M) {\n\tt.Skip()\n}\n", "t.Skip"),
		"a whole Python module":        at("test_a.py", "import a\n\npytestmark = pytest.mark.skip()\n\ndef test_a():\n    a()\n", "skip()"),
		"a module's skip below a test": at("test_a.py", "def test_a():\n    a()\npytestmark = pytest.mark.skip()\n", "skip()"),
		"a hook below a test":          at("a.test.js", "it('a', () => {\n  a()\n})\nbeforeEach(() => {\n  skip()\n})\n", "skip()"),
		"a Python fixture":             at("test_a.py", "@fixture\ndef each():\n    skip()\n\ndef test_a():\n    a()\n", "skip()"),
		"a whole JavaScript file":      at("a.test.js", "it('a', () => {\n  /* eslint-disable */\n  skip()\n})\n", "skip()"),
		"a file of no tests":           at("a.js", "function a() {\n  skip()\n}\n", "skip()"),
		"no content":                   around("a_test.go", nil, 1, 1),
		"no line":                      around("a_test.go", []byte(goTest), 0, 0),
		"a line past the end":          around("a_test.go", []byte(goTest), 99, 99),
	} {
		if got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

// The same skip in another test is another finding, and so is what took a
// removed assertion's place when it changes.
func TestFindings_YesDoesNotTravel(t *testing.T) {
	setup := "\tsrv := start(t)\n\tdefer srv.Close()\n\tctx := t.Context()\n"
	body := func(a, b string) string {
		return "package a\n\nfunc TestTheme(t *testing.T) {\n" + setup + a + "}\n\nfunc TestPayment(t *testing.T) {\n" + setup + b + "}\n"
	}
	skip := "\tt.Skip(\"flaky\")\n"
	r, cards := findingRepo(t, "package a\n")
	r.settle(asked(r, cards(body(skip, "")))[0])
	if got := asked(r, cards(body("", skip))); len(got) != 1 {
		t.Errorf("the skip in another test asked %+v", got)
	}
	long := "\ta()\n\tb()\n\tc()\n\td()\n\te()\n"
	r, cards = findingRepo(t, body("", long+"\tassert.Equal(t, 1, total())\n"))
	other := strings.ReplaceAll(long, "()", "2()")
	r.settle(asked(r, cards(body("", other+"\tmustEqual(t, 1, total())\n")))[0])
	if got := asked(r, cards(body("", other+"\t_ = total()\n"))); len(got) != 1 {
		t.Errorf("a changed replacement asked %+v", got)
	}
}

// Change it takes an earlier yes back, for the card and each finding on it.
func TestFindings_ChangeItTakesTheYesBack(t *testing.T) {
	r, cards := findingRepo(t, findingTests)
	skipped := strings.Replace(findingTests, "\tone()", "\tt.Skip(\"flaky\")\n\tone()", 1)
	c := asked(r, cards(skipped))[0]
	r.settle(c)
	d := Deps{Store: Store{Root: t.TempDir()}, Reviews: BinReviews{}}
	back, _ := d.judgeCards(context.Background(), r, []BriefCard{c}, func(string) ([]string, string, error) { return []string{briefChange}, "", nil }, func(string) bool { return false })
	if got := asked(r, cards(skipped)); back == nil || len(got) != 1 {
		t.Errorf("back %v, then asked %+v", back, got)
	}
}

// Change it on each finding of a card about several makes that card new too.
func TestFindings_ChangeItOnEachOfAGroup(t *testing.T) {
	r, cards := findingRepo(t, findingTests)
	both := strings.NewReplacer("\tone()", "\tt.Skip(\"flaky\")\n\tone()", "\ttwo()", "\tt.Skip(\"slow\")\n\ttwo()").Replace(findingTests)
	first := asked(r, cards(both))
	r.settle(first[0])
	d := Deps{Store: Store{Root: t.TempDir()}, Reviews: BinReviews{}}
	listed := cards(both)
	d.judgeCards(context.Background(), r, listed, func(id string) ([]string, string, error) {
		if strings.Contains(id, "digest") {
			return nil, "", nil
		}
		return []string{briefChange}, "", nil
	}, func(string) bool { return false })
	if got := asked(r, cards(both+"\nfunc TestNew(t *testing.T) {}\n")); len(got) != 1 || got[0].ID == first[0].ID {
		t.Errorf("asked %+v, first %s", got, first[0].ID)
	}
}

// Of three like findings, one gone leaves the other two answered.
func TestFindings_LikeFindingsStaySettled(t *testing.T) {
	test := func(name, body string) string { return "func " + name + "(t *testing.T) {\n" + body + "}\n\n" }
	skip := "\tt.Skip(\"flaky\")\n"
	r, cards := findingRepo(t, "package a\n")
	r.settle(asked(r, cards("package a\n\n"+test("TestA", skip)+test("TestB", skip)+test("TestC", skip)))[0])
	if got := asked(r, cards("package a\n\n"+test("TestA", "")+test("TestB", skip)+test("TestC", skip))); len(got) != 0 {
		t.Errorf("asked %+v", got)
	}
}

// A high decision that names no place, once let stand, is not asked after the
// next change to the work.
func TestFindings_PlacelessDecisionAskedOnce(t *testing.T) {
	r := &Run{}
	decisions := func() []BriefCard { return briefDecisions(r, "- [high] Dropped the page.\n") }
	first := asked(r, r.briefCards(nil, decisions(), "a.go"))
	if len(first) != 1 {
		t.Fatalf("asked %+v", first)
	}
	r.settle(first[0])
	again := r.briefCards(nil, decisions(), "a.go")
	if got := asked(r, again); len(got) != 0 || len(flat(again)) != 2 {
		t.Errorf("asked %+v of %+v", got, again)
	}
}

// A yes to one card about several places settles each place.
func TestFindings_GroupedYesSettlesEach(t *testing.T) {
	r, cards := findingRepo(t, findingTests)
	both := strings.NewReplacer("\tone()", "\tt.Skip(\"flaky\")\n\tone()", "\ttwo()", "\tt.Skip(\"slow\")\n\ttwo()").Replace(findingTests)
	got := asked(r, cards(both))
	if len(got) != 1 || len(got[0].Places) != 2 {
		t.Fatalf("asked %+v", got)
	}
	r.settle(got[0])
	if got = asked(r, cards(strings.Replace(both, "\tt.Skip(\"slow\")\n", "", 1))); len(got) != 0 {
		t.Errorf("one skip fewer asked again: %+v", got)
	}
}

// A card for several things is answered only when each of them was: one that is
// known by more than its place is never taken as seen.
func TestFindings_GroupNeedsEveryPlace(t *testing.T) {
	r := &Run{}
	known := BriefCard{Rule: "skipped test", Level: review.LevelHigh, File: "a_test.go", Places: []string{"x@1"}}
	whole := BriefCard{Rule: "CI or hook change", Level: review.LevelHigh, File: "ci.yml"}
	if got := r.places([]BriefCard{known, whole}); got != nil {
		t.Errorf("places = %v", got)
	}
	decision := BriefCard{Agent: true, Level: review.LevelHigh, File: "a.go", Text: "Dropped the page."}
	got := r.places([]BriefCard{known, decision})
	if len(got) != 2 || got[1] != decision.id() || covered(BriefCard{Places: got}, map[string]bool{"x@1": true}) {
		t.Errorf("places = %v", got)
	}
}

// Sample text makes no card, and neither does an assertion that became a wait.
func TestFindings_QuietOnSamplesAndWaits(t *testing.T) {
	r, cards := findingRepo(t, "package a\n\nfunc TestA(t *testing.T) {\n\tassert.True(t, ok())\n}\n")
	if got := asked(r, cards("package a\n\nfunc TestA(t *testing.T) {\n\twaitFor(t, ok)\n\trun(\"t.Skip(1) //nolint\")\n}\n")); len(got) != 0 {
		t.Errorf("asked %+v", got)
	}
	if got := asked(r, cards("package a\n\nfunc TestA(t *testing.T) {\n\tok()\n}\n")); len(got) != 1 || got[0].Rule != removedAssertRule {
		t.Errorf("a removed assertion asked %+v", got)
	}
}
