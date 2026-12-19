package review

import (
	"strings"
	"testing"
)

// A quiz question shows in rendered Markdown whatever line it ends on: in a
// code block, on a fence's closing line, or on the blank line between two
// blocks (#376). A question the page does not show still counts as unanswered,
// and the reviewer could not reach it.
func TestQuiz_EveryLineOfRenderedMarkdownHasABlock(t *testing.T) {
	doc := "# Push\n\nRun this:\n\n```sh\ngit push\n\ngit status\n```\n\nThen wait.\n\n- one\n- two\n\nDone.\n"
	lines := len(strings.Split(strings.TrimSuffix(doc, "\n"), "\n"))
	for to := 1; to <= lines; to++ {
		state := HandcarState{SelectedFile: "doc.md", CurrentDiff: mdFileDiff(doc)}
		if !state.ShowRenderedMarkdown() {
			t.Fatal("the fixture does not show rendered Markdown")
		}
		state.Quizzes = []Quiz{NormalizeQuiz(Quiz{ID: "q", File: "doc.md", Questions: []Question{
			{ID: "one", Kind: QuestionKindLine, FromLine: min(3, to), ToLine: to, Side: "new", Prompt: "Why?", Options: []string{"a", "b"}, Answer: 0},
		}})}
		shown := len(state.FileQuizItems())
		for _, items := range state.BlockQuizItems() {
			shown += len(items)
		}
		if shown == 0 {
			t.Errorf("a question that ends on line %d shows nowhere", to)
		}
	}
}
