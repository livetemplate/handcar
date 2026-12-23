package review

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/livetemplate/handcar/gitdiff"
	"github.com/livetemplate/handcar/internal/library"
	"github.com/livetemplate/livetemplate"
)

// share.go: a review shared with other people on the same network. The owner,
// who runs handcar, types a name and gets a link; whoever opens it comments
// under that name. A guest has the owner's rights in the review, except that
// they cannot edit files, and cannot change what belongs to the owner's machine
// (the Library, its settings, the site's commands). See ownerOnly.
//
// The name is never taken from the browser: the server ties it to the link's
// secret (shares in the main package) and puts it on the request (WithGuest).

type guestKey struct{}

// WithGuest marks a request's context as coming from the guest name.
func WithGuest(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, guestKey{}, name)
}

// GuestOf is the guest a request comes from, "" for the owner.
func GuestOf(ctx context.Context) string {
	name, _ := ctx.Value(guestKey{}).(string)
	return name
}

// GuestAuthenticator makes the guest's name the user id every action context
// carries, fan-out included; the owner's is "". Session groups stay one per
// browser, as without it.
type GuestAuthenticator struct {
	livetemplate.AnonymousAuthenticator
}

// Identify implements livetemplate.Authenticator.
func (*GuestAuthenticator) Identify(r *http.Request) (string, error) {
	return GuestOf(r.Context()), nil
}

// ReviewTopic is the livetemplate topic every tab subscribes to in Mount, and
// the only one the server's ACL admits.
const ReviewTopic = "review"

// Publisher sends an action to every connection subscribed to a topic:
// livetemplate's LiveHandler.
type Publisher interface {
	Publish(topic, action string, data map[string]interface{}) error
}

// SetLive wires broadcasts to the live handler. Call it once, before serving.
func (c *HandcarController) SetLive(p Publisher) { c.live = p }

// ShareLink is one address of a guest's link, and which network reaches it.
type ShareLink struct {
	URL     string `json:"url"`
	Network string `json:"network"`
}

// Share is one person the review is shared with.
type Share struct {
	Name  string      `json:"name"`
	Links []ShareLink `json:"links"`
}

// maxGuestName bounds a guest's name, which every card of theirs shows.
const maxGuestName = 40

// cleanGuestName is the typed name as it is kept, or why it can't be used.
func cleanGuestName(typed string) (string, error) {
	name := strings.Join(strings.Fields(typed), " ")
	switch {
	case name == "":
		return "", errors.New("Type the reviewer's name.")
	case utf8.RuneCountInString(name) > maxGuestName:
		return "", fmt.Errorf("Use at most %d characters.", maxGuestName)
	case strings.ContainsFunc(name, func(r rune) bool { return !unicode.IsPrint(r) }):
		return "", errors.New("The name has a character that cannot be shown.")
	case slices.ContainsFunc([]string{AuthorAgent, AuthorReviewer, ownerByline}, func(s string) bool { return strings.EqualFold(s, name) }):
		return "", fmt.Errorf("%q already names someone in the review. Use another name.", name)
	}
	return name, nil
}

// CanShare reports whether this page offers Share: the owner's, where the
// server can make a link.
func (s HandcarState) CanShare() bool { return s.Shareable && s.Person == "" && !s.SessionEnded }

// Guest reports whether this tab is a guest's.
func (s HandcarState) Guest() bool { return s.Person != "" }

// OpenShare opens the Share dialog.
func (c *HandcarController) OpenShare(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	state.ShareOpen, state.ShareError, state.ShareDraft, state.MoreMenuOpen = true, "", "", false
	state.Shares = c.sharedWith()
	return state, nil
}

// CloseShare closes it. The links go on working.
func (c *HandcarController) CloseShare(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	state.ShareOpen, state.ShareError, state.ShareDraft = false, "", ""
	return state, nil
}

// ShareReview makes the link for the person whose name the dialog sent. The
// same name again shows the link they already have.
func (c *HandcarController) ShareReview(state HandcarState, ctx *livetemplate.Context) (HandcarState, error) {
	if err := ownerOnly(ctx); err != nil {
		return state, err
	}
	if c.ShareWith == nil {
		return state, errors.New("this review cannot be shared")
	}
	typed := ctx.GetString("reviewer")
	name, err := cleanGuestName(typed)
	var share Share
	if err == nil {
		share, err = c.ShareWith(name)
	}
	if err != nil {
		state.ShareError, state.ShareDraft = err.Error(), typed
		return state, nil
	}
	state.ShareError, state.ShareDraft = "", ""
	c.sharesMu.Lock()
	c.shares = slices.DeleteFunc(c.shares, func(s Share) bool { return s.Name == share.Name })
	c.shares = slices.Insert(c.shares, 0, share) // the newest link on top
	c.sharesMu.Unlock()
	state.Shares = c.sharedWith()
	return state, nil
}

func (c *HandcarController) sharedWith() []Share {
	c.sharesMu.Lock()
	defer c.sharesMu.Unlock()
	return slices.Clone(c.shares)
}

// shared reports whether anyone was given a link in this launch. Until then
// nothing below costs a review of one person anything.
func (c *HandcarController) shared() bool {
	c.sharesMu.Lock()
	defer c.sharesMu.Unlock()
	return len(c.shares) > 0
}

// peersChanged tells every other browser that this one changed the review.
func (c *HandcarController) peersChanged() {
	if c.shared() {
		go c.broadcast("CommentsChanged") // not from inside the action's own turn
	}
}

// lockShared starts a change to what the reviewers decide together. Each of
// those files is saved whole, so a change holds the lock from reading the other
// person's last one to saving its own: defer c.lockShared(&state)(). It is not
// reentrant.
func (c *HandcarController) lockShared(state *HandcarState) (unlock func()) {
	c.sharedMu.Lock()
	c.takeShared(state)
	return c.sharedMu.Unlock
}

// takeShared reads what the reviewers decide together from disk again.
func (c *HandcarController) takeShared(state *HandcarState) {
	if !c.shared() {
		return
	}
	c.applyDecisions(state)
	c.applyHidden(state)
	state.Applied = loadAppliedSet(c.CSVPath)
	c.applyQuestionAnswers(state)
	if len(state.Quizzes) > 0 {
		state.QuizAnswers = loadQuizAnswers(c.quizAnswersPath())
	}
}

// errOwnerOnly refuses a guest what only the owner may do.
var errOwnerOnly = errors.New("only the person who shared this review can do this")

// ownerOnly is the one gate on the actions a guest may not use: those that edit
// files, and those that change the owner's machine. The page shows a guest none
// of them; TestActions_OwnerOnly holds every action to a list.
func ownerOnly(ctx *livetemplate.Context) error {
	if ctx != nil && ctx.UserID() != "" {
		return errOwnerOnly
	}
	return nil
}

// ownerByline is how a guest's page names the owner's comments.
const ownerByline = "owner"

// PeopleFileName records who wrote each comment a guest made: one
// {"id","person"} line each. It is a file of its own, not a column, because an
// older binary rewrites comments.csv without the columns it doesn't know.
const PeopleFileName = library.PeopleFile

func peoplePath(csvPath string) string { return filepath.Join(filepath.Dir(csvPath), PeopleFileName) }

// recordAuthors notes the guest who wrote each comment that is not saved yet.
// It runs before the comments are saved, so whoever reads a row can already
// see that it is not the owner's.
func recordAuthors(csvPath string, comments []Comment) error {
	var recs []any
	for _, cm := range comments {
		if cm.Author != "" && cm.base.ID == "" {
			recs = append(recs, library.PeopleRecord{ID: cm.ID, Person: cm.Author})
		}
	}
	return AppendJSONL(peoplePath(csvPath), recs...)
}

// samePerson reports whether two names are one person's. Case does not tell
// them apart: a name is typed again after a restart. "" is the owner only.
func samePerson(a, b string) bool { return strings.EqualFold(a, b) }

// loadDiffFor is loadDiffCached for a path the page sent. A guest can open the
// files of the review and no other: not what git ignores, nor a dot file, nor
// what lies beside a file that is reviewed on its own.
func (c *HandcarController) loadDiffFor(state *HandcarState, path string) (*gitdiff.FileDiff, error) {
	if state.Guest() && !fileInList(state.Files, path) {
		return nil, fmt.Errorf("%s is not in this review", path)
	}
	return c.loadDiffCached(state.Base, path)
}

// applyPerson fits a tab's comments to whose tab it is: another person's
// unfinished draft is left out, and each card gets its byline. Saving stays
// safe, since persist keeps every row a tab never loaded. It needs the authors
// applyProcessed reads.
func (c *HandcarController) applyPerson(state *HandcarState) {
	kept := make([]Comment, 0, len(state.Comments))
	for _, cm := range state.Comments {
		cm.NotMine = !samePerson(cm.Author, state.Person)
		if cm.NotMine && cm.Draft {
			continue
		}
		cm.Byline = cm.Author
		if cm.Byline == "" && state.Guest() {
			cm.Byline = ownerByline
		}
		kept = append(kept, cm)
	}
	state.Comments = kept
}

// sign puts the tab's person on a comment it makes.
func (s HandcarState) sign(cm *Comment) { cm.Author, cm.Byline = s.Person, s.Person }

// errNotYours refuses a change to the words or the place of someone else's
// comment: it would put words under their name.
var errNotYours = errors.New("only the person who wrote this comment can change it")

// ownComment finds comment id for an action that rewrites, moves or deletes it.
func ownComment(state HandcarState, action, id string) (int, error) {
	if id == "" {
		return -1, fmt.Errorf("%s: missing id", action)
	}
	idx := slices.IndexFunc(state.Comments, func(cm Comment) bool { return cm.ID == id })
	if idx < 0 {
		return -1, fmt.Errorf("%s: id %s not found", action, id)
	}
	if !samePerson(state.Comments[idx].Author, state.Person) {
		return -1, errNotYours
	}
	return idx, nil
}

// personFile is where a tab's person keeps one of their own files: the owner
// where it always was, a guest under people/<name's hash> in the store.
func (c *HandcarController) personFile(person, name, owners string) string {
	if person == "" {
		return owners
	}
	return filepath.Join(filepath.Dir(c.CSVPath), "people", hashBytes([]byte(strings.ToLower(person)))[:16], name)
}

// prefsPath is person's view preferences.
func (c *HandcarController) prefsPath(person string) string {
	return c.personFile(person, "ui-prefs.json", c.UIPrefsPath)
}

// sessionOver is how the review ended, for the tabs of whoever did not end it.
type sessionOver struct {
	approved bool
	quit     bool // stopped with Quit: no agent was there to tell
	by       string
}

// ReviewEnded shows in this tab that someone ended the review in another.
func (c *HandcarController) ReviewEnded(state HandcarState, _ *livetemplate.Context) (HandcarState, error) {
	if over := c.over.Load(); over != nil {
		if !state.SessionEnded && !state.Quitting {
			state = c.materializeDraft(state) // the comment still being typed here
		}
		if over.quit {
			state.Quitting = true
			return state, nil
		}
		state.SessionEnded, state.SessionApproved, state.EndedBy = true, over.approved, over.by
		if state.EndedBy == state.Person {
			state.EndedBy = ""
		} else if state.EndedBy == "" {
			state.EndedBy = ownerByline
		}
		clearUndo(&state)
	}
	return state, nil
}

// broadcast dispatches action to every open tab of every browser, and each tab
// re-runs it against its own state. With no tab open nothing happens: one that
// opens later reads current state on Mount.
func (c *HandcarController) broadcast(action string) {
	if c.live == nil {
		return
	}
	if err := c.live.Publish(ReviewTopic, action, nil); err != nil {
		slog.Warn("broadcast: publish failed", "action", action, "err", err)
	}
}
