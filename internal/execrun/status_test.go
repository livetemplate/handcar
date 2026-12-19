package execrun

import (
	"testing"
	"time"
)

func TestStatus_WhoTheRunWaitsOn(t *testing.T) {
	now := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	pr := "https://git.example/acme/app/pull/605"
	for _, c := range []struct {
		name  string
		run   Run
		you   bool
		step  string
		since time.Duration
		want  Status
	}{
		{"a review waits", Run{Stage: StageCodeReview}, true, "Code review", 3*time.Hour + 10*time.Minute,
			Status{WaitYou, "Waiting on you · Code review", "3 h 10 min so far · the run goes on when you are done"}},
		{"the agent builds", Run{Stage: StageBuild}, false, "Build", 20 * time.Second,
			Status{WaitAgent, "The agent is working · Build", "under a minute so far · nothing for you to do"}},
		{"CI and reviewers", Run{Stage: StageWatch, RepoState: RepoState{PR: pr}, Rounds: 1}, false, "Pull request", 6 * time.Minute,
			Status{WaitOthers, "Waiting on CI and reviewers · pull request 605", "round 2 · 6 min so far · nothing for you to do"}},
		{"a release", Run{Stage: StageWatch, RepoState: RepoState{PR: pr}, WaitRelease: &ReleaseWait{Repo: "lvt", PR: pr, Merged: []string{"livetemplate"}}}, false, "Pull request", 40 * time.Minute,
			Status{WaitOthers, "Waiting on a release of livetemplate · pull request 605", "round 1 · 40 min so far · the agent updates the dependency once it is out"}},
		{"no host", Run{Stage: StageWatch}, false, "Pull request", 2 * time.Minute,
			Status{WaitOthers, "Waiting on a person · the branch is pushed", "round 1 · 2 min so far · nothing for you to do"}},
		{"a bot's round", Run{Stage: StageFix, RepoState: RepoState{PR: pr}, BotRound: true, Rounds: 2}, false, "Pull request", time.Minute,
			Status{WaitAgent, "The agent is fixing what a bot said · pull request 605", "round 3 · 1 min so far · nothing for you to do"}},
		{"a person's round", Run{Stage: StageFix, RepoState: RepoState{PR: "https://review.example/c/app/+/change"}}, false, "Pull request", time.Minute,
			Status{WaitAgent, "The agent is fixing review comments · the pull request", "round 1 · 1 min so far · nothing for you to do"}},
		{"a pause", Run{Stage: StagePaused, PausedAt: StageWatch, RepoState: RepoState{PR: pr}, Rounds: 3}, false, "Pull request", 5 * time.Minute,
			Status{WaitYou, "Waiting on you · the run is paused", "round 4 · 5 min so far · the run goes on when you are done"}},
	} {
		got, ok := c.run.Status(c.you, c.step, now.Add(-c.since), now)
		if !ok || got != c.want {
			t.Errorf("%s:\n got %+v %v\nwant %+v", c.name, got, ok, c.want)
		}
	}
	for _, stage := range []Stage{StageDone, StageAbandoned, StageDetached} {
		if _, ok := (&Run{Stage: stage}).Status(false, "Merge", now, now); ok {
			t.Errorf("a %s run has a status", stage)
		}
	}
}

func TestPlanProgress(t *testing.T) {
	plan := "# Plan\n\n## Progress\n- [x] Read the code\n- [X] Add the field\n* [ ] Test it\n  - [ ] On a phone\n- not a step\n- [] nor this\n\n```md\n- [x] in a code block\n```\n"
	if done, total := PlanProgress(plan); done != 2 || total != 4 {
		t.Errorf("%d of %d, want 2 of 4", done, total)
	}
	if done, total := PlanProgress("Steps:\n1. One\n2. Two\n"); done != 0 || total != 0 {
		t.Errorf("a plan with no tracker: %d of %d", done, total)
	}
}
