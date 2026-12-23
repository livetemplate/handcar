package execrun

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/livetemplate/handcar/internal/flock"
	"github.com/livetemplate/handcar/internal/review"
)

// A small change is asked about in the chat, not on a review page. The run
// writes the question to its folder and hands the agent a task: ask the user,
// and send the answer with `exec answer`. The run's page shows the same
// question, so the user can answer there too, and the first answer wins.
//
// An answer counts only for the question it names, and a question only for
// the content it was made from. handcar computes that content itself, again
// when the answer is in, so a yes never covers a later commit or text.

// ChatAsk is the question a small run waits on.
type ChatAsk struct {
	// ID is random: an answer to an earlier question never names this one.
	ID string `json:"id"`
	// Kind is chatPush, chatReply or chatMerge, and Content the hash of what
	// the question is about.
	Kind    string `json:"kind"`
	Content string `json:"content"`
	// Left is what the merge question listed as not dealt with. It is kept as
	// it was shown: the merge itself looks for anything said since (unshown).
	Left string `json:"left,omitempty"`
}

const (
	chatPush  = "push"
	chatReply = "reply"
	chatMerge = "merge"

	// chatQuestion starts the id of a question asked in the chat, and chatStep
	// is its one step.
	chatQuestion = ownQuestion + "chat-"
	chatStep     = "next"

	pushIt   = "Push it"
	postIt   = "Post it"
	mergeIt  = "Merge it"
	notYet   = "Not yet"
	changeIt = "Change something"
	showIt   = "Show me the change"

	// fromChat and fromPage are PageAnswer.From.
	fromChat = "chat"
	fromPage = "page"

	answerLock = "answer.lock"
)

// AnswerInChat records the user's answer to question qid of run id, as the
// agent reports it: the option they picked, and their own words. It takes no
// run lock, which the `exec next` that waits for the answer holds.
//
// Only a question asked in the chat can be answered this way. Any other, such
// as a pause, is the user's to answer on the run's page.
func (s Store) AnswerInChat(id, qid, pick, words string) error {
	if _, err := s.Load(id); err != nil {
		return err
	}
	if words = strings.TrimSpace(words); words == "" {
		return errors.New("say what the user wrote")
	}
	q, ok := s.PendingQuestion(id)
	if !ok || q.ID != qid {
		return ErrStaleQuestion
	}
	if !ChatQuestion(qid) {
		return errors.New("that question is not for the chat; the user answers it on the run's page")
	}
	if !offers(q.Steps[0], pick) {
		var labels []string
		for _, o := range q.Steps[0].Options {
			labels = append(labels, fmt.Sprintf("%q", o.Label))
		}
		return fmt.Errorf("%q is not an option of this question; pick one of %s", pick, strings.Join(labels, ", "))
	}
	return s.answer(id, PageAnswer{ID: qid, From: fromChat, Words: words, Steps: map[string]StepPick{chatStep: {Picked: []string{pick}}}})
}

// ChatQuestion reports whether qid names a question a small run asks in the
// chat. It asks for a push, a reply or a merge, and never for a pause.
func ChatQuestion(qid string) bool { return strings.HasPrefix(qid, chatQuestion) }

// AsksInChat reports whether run id waits for the answer to such a question.
func (s Store) AsksInChat(id string) bool {
	q, ok := s.PendingQuestion(id)
	return ok && ChatQuestion(q.ID)
}

// answer records a, unless its question has an answer or is no longer asked.
func (s Store) answer(id string, a PageAnswer) error {
	// The chat and the page can answer at the same moment: the first one counts.
	unlock, err := flock.Lock(filepath.Join(s.Dir(id), answerLock))
	if err != nil {
		return err
	}
	defer unlock()
	if q, ok := s.PendingQuestion(id); !ok || q.ID != a.ID {
		return ErrStaleQuestion
	}
	return writeJSON(filepath.Join(s.Dir(id), AnswerFile), a)
}

// asksInChat reports whether there is somewhere to ask with no review page:
// a chat, or the run's page.
func (d Deps) asksInChat() bool { return d.session() || d.Page != nil }

// inChat reports whether r asks its next question in the chat. ChatShow is
// set while the user looks at the change on a review page in place of that.
func (d Deps) inChat(r *Run) bool {
	return r.small() && r.goesOn() && !r.ChatShow && d.asksInChat()
}

// chatSay is a question as a stage makes it.
type chatSay struct {
	kind, header, prompt string
	// about is what the question is about beside the prompt itself: the commit
	// or the tree, and the texts that are sent.
	about   []string
	left    string // see ChatAsk.Left
	options []review.QuestionOption
}

// askInChat asks q and returns the answer once there is one for exactly this
// content. waiting says that the calling agent has the question already, and
// this call waits for the answer. got is false when the caller must look
// again: an answer came in, and what it was given for is computed anew.
//
// In a session the first call ends with ErrHandedOff, once the question is
// saved: an answer given before the next call starts still counts.
func (d Deps) askInChat(ctx context.Context, r *Run, waiting bool, say chatSay) (a PageAnswer, got bool, err error) {
	content := hashBytes([]byte(strings.Join(append([]string{r.ID, say.kind, say.prompt}, say.about...), "\x00")))
	fresh := r.ChatAsk == nil || r.ChatAsk.Kind != say.kind || r.ChatAsk.Content != content
	if !fresh {
		if a := d.Store.pageAnswer(r.ID); a.ID == r.ChatAsk.ID {
			r.ChatAsk = nil // saved with what the answer changes
			r.resumed()
			return a, true, d.answered(r)
		}
	} else {
		id, err := randomID()
		if err != nil {
			return a, false, err
		}
		if r.ChatAsk != nil {
			fmt.Fprintln(d.Out, "ASK    What you were asked about changed, so handcar asks again.")
		}
		r.ChatAsk = &ChatAsk{ID: chatQuestion + id, Kind: say.kind, Content: content, Left: say.left}
		r.stopped()
		waiting = false
	}
	q := review.QuestionSet{ID: r.ChatAsk.ID, NoWork: true, Steps: []review.QuestionStep{{ID: chatStep, Header: say.header, Prompt: say.prompt, Options: say.options}}}
	if err := writeJSON(d.path(r, QuestionFile), q); err != nil {
		return a, false, err
	}
	// The run's page shows a review in place of a question, so none is left.
	d.leaveReview(r)
	r.Handed = waiting
	var page Review
	if d.Page != nil {
		if page, err = d.Page(r); err == nil {
			r.ShownLink = page.Link()
		} else if !d.session() {
			return a, false, err
		} else {
			fmt.Fprintf(d.Out, "NOTE   the run's page did not start: %v\n", err)
		}
	}
	if err := d.Store.Save(r); err != nil {
		return a, false, err
	}
	switch {
	case !d.session():
		fmt.Fprintf(d.Out, "ASK    on the run's page; this waits for the answer\n")
		d.printLinks(page)
		d.openReview(r, page)
	case waiting:
		fmt.Fprintf(d.Out, "ASK    this waits for the answer to question %s\n", q.ID)
	case page.Ready != "":
		fmt.Fprintf(d.Out, "PAGE   %s   you can answer here too\n", page.Link())
	}
	if fresh {
		d.notifyAt(ctx, r, page, chatSummary[say.kind])
	}
	if d.session() && !waiting {
		notes := r.Notes // for the stage's own task, not this one
		r.Notes = nil
		err := d.do(ctx, r, Task{Kind: TaskAsk, Text: prompt("ask", map[string]any{"Run": r.ID, "Cmd": Command, "Question": q.ID, "Prompt": say.prompt, "Options": say.options})})
		r.Notes = notes
		return a, false, err
	}
	return a, false, d.waitAnswer(ctx, r, q.ID)
}

// chatSummary is what a notification says for a question in the chat.
var chatSummary = map[string]string{
	chatPush:  "A question about the push waits for your answer.",
	chatReply: "A question about a reply on the pull request waits for your answer.",
	chatMerge: "The pull request is ready to merge. The run waits for your answer.",
}

// waitAnswer returns once question qid has an answer, or the user set a size
// that changes how the run asks, or closed the run.
func (d Deps) waitAnswer(ctx context.Context, r *Run, qid string) error {
	for {
		if d.Store.pageAnswer(r.ID).ID == qid {
			return nil
		}
		if d.sizeMoves(r) {
			return errSizeAsked
		}
		if stage := d.closeAsked(r); stage != "" {
			return errors.Join(d.answered(r), &errCloseAsked{stage})
		}
		select {
		case <-ctx.Done():
			return &StopError{Err: ctx.Err(), Reason: "The run stopped while its question waited for an answer. `" + r.resume + "` asks it again; an answer given meanwhile counts."}
		case <-time.After(d.glance()):
		}
	}
}

// glance is how often a wait looks at the files of the run's folder.
func (d Deps) glance() time.Duration {
	if d.Poll <= 0 || d.Poll > time.Second {
		return time.Second
	}
	return d.Poll
}

// leaveReview closes the run's last review: the page asks something else now.
func (d Deps) leaveReview(r *Run) {
	if r.ReviewStore != "" {
		d.stopReview(r.ReviewStore)
	}
	r.ReviewStore, r.ReviewLink, r.ShownLink, r.AskedQuestion = "", "", "", ""
}

// dropChat takes back the question the run asks in the chat, if it asks one.
func (s Store) dropChat(r *Run) error {
	if r.ChatAsk == nil {
		return nil
	}
	r.ChatAsk = nil
	if err := os.Remove(filepath.Join(s.Dir(r.ID), QuestionFile)); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// picked is what a chooses: an option's label, or what the user typed on the
// page. Typed text is an instruction, also beside an option, and never a yes.
func (a PageAnswer) picked() (label, typed string) {
	step := a.Steps[chatStep]
	switch {
	case a.Review:
		return showIt, ""
	case step.Typed != "":
		return changeIt, step.Typed
	case len(step.Picked) > 0:
		return step.Picked[0], a.Words
	}
	return "", ""
}

// approvedBy is how a yes to what was given, for the timeline. The agent
// reports an answer in the chat, and nothing proves who gave it.
func (a PageAnswer) approvedBy(what string) string {
	if a.From != fromChat {
		return what + " approved on the run's page."
	}
	return fmt.Sprintf("%s approved in the chat, as the agent reported it. The user wrote: %q", what, a.Words)
}

func offers(step review.QuestionStep, label string) bool {
	return slices.ContainsFunc(step.Options, func(o review.QuestionOption) bool { return o.Label == label })
}

// askFromNow ends "ask me nothing": the user gave an answer that is no yes, or
// ended a review without approving, so what follows is theirs to rule on.
func (d Deps) askFromNow(r *Run) {
	if !r.AskNothing {
		return
	}
	r.AskNothing = false
	note := "handcar asks you before the merge from now on, as you did not say yes this time."
	fmt.Fprintf(d.Out, "ASK    %s\n", note)
	d.Store.record(r.ID, Entry{Note: note})
}

// changeInChat sends the work back to the build with what the user said. reply
// is the reply the question showed, or "".
func (d Deps) changeInChat(r *Run, before, words, reply string) Stage {
	d.askFromNow(r)
	said := "They wrote: " + words
	if words == "" {
		said = "They did not say what. Ask them before you change anything."
	}
	if reply != "" {
		said += "\nThe reply for the pull request is in " + d.path(r, repliesFile) + ". If they want it changed, change it there."
	}
	r.Notes = append(r.Notes, "The user wants a change before "+before+". "+said)
	r.SendBacks, r.MergeTree, r.SendCard = 0, "", ""
	// Written for the work as it was: the next commit gets a message of its own.
	_ = os.Remove(d.path(r, commitMsgName(r)))
	fmt.Fprintf(d.Out, "ASK    You asked for a change before %s; back to the build\n", before)
	return StageBuild
}

// showInChat has the stage open its review page, as the user asked.
func (d Deps) showInChat(r *Run) {
	r.ChatShow = true
	d.Store.record(r.ID, Entry{Note: "You asked to see the change."})
}

// headline is the one line that says what the change does: the pull request's
// title, or before there is one, the task.
func (d Deps) headline(r *Run) string {
	first := func(name string) string {
		text, _ := readDraft(d.path(r, name))
		line, _, _ := strings.Cut(text, "\n")
		return strings.TrimSpace(strings.TrimLeft(line, "# "))
	}
	return OneLine(cmp.Or(first(d.prName(r)), upperFirst(r.SizeWhy), first(inputFile)), 200)
}

// risksText is the risky items of a question, a line each.
func risksText(risks []BriefCard) string {
	var lines []string
	for _, c := range risks {
		if c.Agent {
			lines = append(lines, "• The agent decided: "+c.said()+" ("+c.where()+")")
		} else {
			lines = append(lines, c.listed())
		}
	}
	return strings.Join(lines, "\n")
}

// overText says that the change is past the limits and stays small at the
// user's word, or "".
func (r *Run) overText() string {
	if r.SizeGrew == "" {
		return ""
	}
	return "It is over the limits for small: " + r.SizeGrew + "."
}

// paragraphs is the parts that say something, each on its own lines.
func paragraphs(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return strings.TrimSpace(p) == "" }), "\n")
}

var (
	optChange = review.QuestionOption{Label: changeIt, Detail: "The agent makes the change you describe, and handcar asks again."}
	optShow   = review.QuestionOption{Label: showIt, Detail: "The change opens on a review page."}
)

// pushInChat is the code review of a small change. It asks only when there is
// a risk: a card the user must rule on, a reply that others will read, or
// work that no command checked. Without one the run goes on. m is the size of
// the change as it is now. show is true when the user wants the code review's
// page.
func (d Deps) pushInChat(ctx context.Context, r *Run, m Measured, waiting bool) (next Stage, show bool, err error) {
	why, reply, risks := d.unchecked(r), d.reply(r), r.openRisks()
	if why == "" && reply == "" && len(risks) == 0 {
		next, err = d.goOn(ctx, r, false)
		return next, false, err
	}
	tree, err := workTree(ctx, d.path(r, "approval.index"), r)
	if err != nil {
		return "", false, err
	}
	ask := paragraphs(d.headline(r),
		fmt.Sprintf("Push this change? %s. Run %s.", m, r.ID),
		r.overText(), why)
	if len(risks) > 0 {
		ask += "\nLook at this first:\n" + risksText(risks)
	}
	if reply != "" {
		ask += "\nThis reply is posted on the pull request:\n" + reply
	}
	after := "You are asked again before the merge."
	if r.AskNothing {
		after = "You are asked again only if a new risk comes up."
	}
	text, _ := os.ReadFile(d.path(r, d.prName(r)))
	a, got, err := d.askInChat(ctx, r, waiting, chatSay{kind: chatPush, header: "Push", prompt: ask, about: []string{tree, string(text), r.SendCard},
		options: []review.QuestionOption{{Label: pushIt, Detail: "handcar pushes it. " + after}, optChange, optShow}})
	if err != nil {
		return "", false, err
	}
	if !got {
		return StageCodeReview, false, nil
	}
	switch label, words := a.picked(); label {
	case pushIt:
		r.settleRisks()
		if r.ReplySeen = ""; reply != "" {
			r.ReplySeen = hashBytes([]byte(reply))
		}
		note := a.approvedBy("Push")
		fmt.Fprintf(d.Out, "CODE   %s\n", note)
		d.Store.record(r.ID, Entry{Note: note})
		next, err := d.goOn(ctx, r, true)
		return next, false, err
	case showIt:
		d.showInChat(r)
		return "", true, nil
	default:
		return d.changeInChat(r, "the push", words, reply), false, nil
	}
}

// replyInChat asks about a reply that a round posts with no change to the
// code. next is "" when the reply is approved, or when show is true and the
// last review's page opens for it.
func (d Deps) replyInChat(ctx context.Context, r *Run, reply string, waiting bool) (next Stage, show bool, err error) {
	ask := paragraphs(d.headline(r), fmt.Sprintf("Post this reply on %s? Run %s.", prLabel(r.PR), r.ID), reply)
	a, got, err := d.askInChat(ctx, r, waiting, chatSay{kind: chatReply, header: "Reply", prompt: ask, about: []string{r.Committed},
		options: []review.QuestionOption{{Label: postIt, Detail: "handcar posts it for others to read."}, optChange, optShow}})
	if err != nil {
		return "", false, err
	}
	if !got {
		return StagePushReview, false, nil
	}
	switch label, words := a.picked(); label {
	case postIt:
		r.ReplySeen = hashBytes([]byte(reply))
		note := a.approvedBy("Reply")
		fmt.Fprintf(d.Out, "REPLY  %s\n", note)
		d.Store.record(r.ID, Entry{Note: note})
		return "", false, nil
	case showIt:
		d.showInChat(r)
		return "", true, nil
	default:
		return d.changeInChat(r, "the reply", words, reply), false, nil
	}
}

// mergeInChat is the merge approval of a small change of size m, whose pull
// request text is text. next is "" when r.MergeTree holds the approval, or
// when show is true and the review before the merge opens.
func (d Deps) mergeInChat(ctx context.Context, r *Run, m Measured, text string, waiting bool) (next Stage, show bool, err error) {
	tree, err := git(ctx, r.Worktree, "rev-parse", r.Pushed+"^{tree}")
	if err != nil {
		return "", false, err
	}
	var left string
	if r.ChatAsk != nil {
		left = r.ChatAsk.Left
	} else if _, items, ok := strings.Cut(d.outstanding(ctx, r), "\n\n"); ok {
		left = strings.TrimSpace(items)
	}
	risks, why := r.openRisks(), d.unchecked(r)
	if r.AskNothing && why == "" && r.checksPassed() && left == "" && r.SizeGrew == "" && len(risks) == 0 {
		r.MergeTree = mergeApproval(tree, text)
		note := fmt.Sprintf("Merging commit %.10s with no question, as you asked for this change.", r.Pushed)
		fmt.Fprintf(d.Out, "MERGE  %s\n", note)
		d.Store.record(r.ID, Entry{Note: note})
		return "", false, nil
	}
	ask := paragraphs(d.headline(r),
		fmt.Sprintf("Merge %s at commit %s? %s. Run %s.", prLabel(r.PR), r.Pushed, m, r.ID),
		cmp.Or(why, r.passedText()), r.overText())
	if len(risks) > 0 {
		ask += "\nLook at this first:\n" + risksText(risks)
	}
	if r.Opened != "" && r.Opened != r.Pushed {
		log, err := git(ctx, r.Worktree, "log", "--reverse", "--first-parent", "--format=• %h %s", r.Opened+".."+r.Pushed)
		if err != nil {
			return "", false, err
		}
		ask += "\nPushed since the first push:\n" + log
	}
	if left != "" {
		ask += "\nNot dealt with yet. The merge leaves these as they are:\n" + left
	}
	if n := r.unsettled(); n > 0 {
		ask += fmt.Sprintf("\n%s made without you %s on the page that %q opens.", decisionCount(n), isAre(n), showIt)
	}
	a, got, err := d.askInChat(ctx, r, waiting, chatSay{kind: chatMerge, header: "Merge", prompt: ask, about: []string{r.Pushed, tree, text}, left: left,
		options: []review.QuestionOption{
			{Label: mergeIt, Detail: "handcar merges this commit, and removes the run's branch."},
			{Label: notYet, Detail: "The pull request stays open. You are asked again after a new commit, or you can merge it on its own page."},
			optChange, optShow}})
	if err != nil {
		return "", false, err
	}
	if !got {
		return StageMerge, false, nil
	}
	switch label, words := a.picked(); label {
	case mergeIt:
		r.MergeTree = mergeApproval(tree, text)
		note := a.approvedBy(fmt.Sprintf("Merge of commit %.10s", r.Pushed))
		fmt.Fprintf(d.Out, "MERGE  %s\n", note)
		d.Store.record(r.ID, Entry{Note: note})
		return "", false, nil
	case notYet:
		d.askFromNow(r)
		r.MergeDeclined = r.Pushed
		note := "You said not to merge yet. The pull request stays open."
		fmt.Fprintf(d.Out, "MERGE  %s\n", note)
		d.Store.record(r.ID, Entry{Note: note})
		return StageWatch, false, nil
	case showIt:
		if r.Reviewed == r.Pushed {
			r.Reviewed = r.Base // approved before, and asked for again: all of it is shown
		}
		d.showInChat(r)
		return "", true, nil
	default:
		return d.changeInChat(r, "the merge", words, ""), false, nil
	}
}

// checksPassed reports whether a command of the goal ran, and every one passed.
func (r *Run) checksPassed() bool {
	return len(r.CheckRound) > 0 && !slices.ContainsFunc(r.CheckRound, func(c CheckRecord) bool { return !c.OK })
}

// passedText names the goal's commands that passed.
func (r *Run) passedText() string {
	if !r.checksPassed() {
		return ""
	}
	var cmds []string
	for _, c := range r.CheckRound {
		cmds = append(cmds, "`"+c.Command+"`")
	}
	return "Passed: " + strings.Join(cmds, ", ") + "."
}
