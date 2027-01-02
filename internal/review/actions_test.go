package review

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/livetemplate/livetemplate"
)

// ownerActions edit files or change the owner's machine. Each starts with
// ownerOnly, and a guest's page shows none of them.
var ownerActions = strings.Fields(`
	AddOutlineItem CutOutlineItem EditOutline JoinOutlineItem MoveOutlineItem RequestOutline ResetOutline
	RestoreOutlineItem SendOutline SetOutlineItem CheckOutline ListClaims StopClaims
	Edit ToggleEditing AskUnlock UnlockAndPause ToggleSuggestAsIWrite UseDiskText DismissClash RestoreVersion
	AddBenchmarkCase CopyCheckToUserFolder CreateBenchmark RunBenchmark CreateSkill DismissLearned
	DismissPastReviews ReadPastReviews OpenPastReviews ToggleBootStore DismissSkillNotice	DismissSkillScope ForgetImport HideShortcut ShowShortcut ImportSkill LabelJudgment
	LearningAction EditLearning SaveLearning RegenerateSkill RestoreRuleVersion RestoreSkillVersion
	ToggleAgentPointers ToggleAutoAccept ToggleAutoLearn ToggleLearnFromEdits ToggleCheckEnabled
	TrustSiteRun TrustVale UndoLearned ReviewLearned SetEditor ToggleLibrary OpenChecks
	OpenShortcutLibrary ShouldHaveAsked OpenShare ShareReview
`)

// guestActions are every other action: they change this tab, the review both
// people share, or the person's own files.
var guestActions = strings.Fields(`
	AcceptRipple AcceptSuggestion AddComment AnswerAccept AnswerAcceptRest AnswerGo AnswerOther
	AnswerPick AnswerQuestion AnswerQuestionOther AnswerSend AnswerSkip AnswerSummaryOpen
	ApproveAndEnd BenchmarksUpdated CancelNextStep CancelReply CancelUnlock ChangeQuestionAnswers
	ChecksUpdated ClearFlash ClearSelection ClearSuggestionDecision CloseFiles CloseMoreMenu
	ClosePreviewCard CloseQuestionOther CloseSearch CloseShare CloseTOC CommentOnClaim IgnoreClaim QueueClaim ReadClaim CommentsChanged CursorDown
	CursorUp CycleScheme CycleTheme DeleteComment DiffSinceLook DiffVersion DismissAllFindings
	DismissFinding DismissNav DismissResolveUndo DismissSinceLook DismissSiteRun DismissUndo
	EditComment EndSession EndWalkthrough EnqueueComment EscapeKey ExitVersionView ExpandCheck
	ExpandNav ExpandSkill FocusComment FocusHTMLBlock HideComment HideFinding HideQuestion
	HideSuggestion HideSuggestionGroup JumpToAnchor JumpToAnnotation JumpToComment JumpToFinding
	JumpToQuestion JumpToQuizLine JumpToReadFrontier JumpToSearchResult JumpToSuggestion
	LLMStatusChanged LibraryUpdated LiveAttached MarkUnread Mount NavNext NavPrev NavigateToHeading
	NextFile OnConnect OpenAnnotations OpenFileComment OpenQuestionOther OpenReply OpenSearch
	OpenStillOpen OpenSuggestion OpenTOC PickQuestionOption PostReply PrevFile PullOutDigestEntry
	ReadSection QuestionStepTo QueueAllFindings QueueFinding QueueJudgment Quit RaiseBox ReanchorComment
	ReenqueueComment RefreshDiff RejectRipple RejectSuggestion ReportViewport RequestExplain
	RequestQuiz RequestRevert ResolveAll RestoreAllDismissed RestoreDismissed ResumeAgent
	RetakeQuiz RevealMechanical ReviewEnded RunJudges SaveDraft SaveReplyDraft SelectBlock
	SelectCheck SelectDiagramPart SelectFile SelectImageArea SelectLine SelectRegion SelectSection SelectText SendQuestionAnswers
	SetAnnShow SetBase SetChecksFilter SetChecksKind SetChecksQuery SetChecksSource
	SetCommentFilter SetFileFilter SetFileViewMode SetHTMLView SetLearnFilter SetLibraryTab
	SetMarkdownView SetProxyURL SetSearchQuery SetURLHash SetUnderstandTab ShowHiddenFindings
	ShowHiddenSuggestions ShowMoreShortcutChips ShowQuestion SiteRunOffered StartWalkthrough
	StepFinding ToggleAdded ToggleAgentPause ToggleAnnKind ToggleAnnotations ToggleAnswers ToggleAutoAdvance
	ToggleBoxes ToggleCheckStrip ToggleCommentList ToggleDigest ToggleDrawerOrder ToggleFileScope
	ToggleFileView ToggleFiles ToggleFocusMode ToggleFoldMechanical ToggleHideWhitespace
	ToggleIgnoreVerdict ToggleKeyboardHelp ToggleLiveView ToggleMoreMenu ToggleOutline TogglePassingGroups
	StopOutline
	ToggleQuestionResolved ToggleQueueScope ToggleRawView ToggleRegionSelect ToggleResolved
	ToggleRow ToggleSearchScope ToggleShowResolved ToggleSuggestions ToggleTOC ToggleUnderstand
	ToggleViewed UndoDelete UndoResolveAll UnfocusAnnotation UnhideAllResolved UnhideSuggestions
	UseShortcut ViewVersion WalkNext WalkPrev
`)

// Every action the page can call is listed once, and each of the owner's
// refuses a guest before it does anything. livetemplate has no hook before an
// action runs, so this test is where the rule lives: a new action fails it
// until someone decides who may call it.
func TestActions_OwnerOnly(t *testing.T) {
	sig := reflect.TypeOf((*HandcarController)(nil).Mount)
	listed := map[string]int{}
	for _, n := range append(slices.Clone(ownerActions), guestActions...) {
		listed[n]++
	}
	dir := t.TempDir()
	c := &HandcarController{CSVPath: filepath.Join(dir, "comments.csv"), RepoPath: dir,
		LibraryDir: filepath.Join(dir, "library"), ChecksDir: filepath.Join(dir, "checks")}
	v := reflect.ValueOf(c)
	seen := map[string]bool{}
	for i := range v.NumMethod() {
		name := v.Type().Method(i).Name
		if v.Method(i).Type() != sig {
			continue
		}
		seen[name] = true
		switch listed[name] {
		case 0:
			t.Errorf("%s isn't listed: may a guest of a shared review call it? Add it to ownerActions or guestActions", name)
		case 1:
		default:
			t.Errorf("%s is listed twice", name)
		}
	}
	for n := range listed {
		if !seen[n] {
			t.Errorf("%s is listed but isn't an action", n)
		}
	}
	for _, name := range ownerActions {
		if err := callAsGuest(v.MethodByName(name)); !errors.Is(err, errOwnerOnly) {
			t.Errorf("a guest's %s: %v, want errOwnerOnly", name, err)
		}
	}
}

// callAsGuest runs an action as Sara. A panic means the action did work before
// it checked who called.
func callAsGuest(m reflect.Value) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panicked before refusing: %v", r)
		}
	}()
	ctx := livetemplate.NewContext(context.TODO(), "action", map[string]interface{}{}).WithUserID("Sara")
	out := m.Call([]reflect.Value{reflect.ValueOf(HandcarState{Person: "Sara"}), reflect.ValueOf(ctx)})
	err, _ = out[1].Interface().(error)
	return err
}
