package pipeline

import (
	"testing"
	"time"
)

func TestCheckNarrowResources(t *testing.T) {
	now := t0
	devbox := RunnerSeen{Name: "devbox", Capabilities: []string{"emulator"}, LastSeen: now.Add(-time.Minute)}
	gone := RunnerSeen{Name: "mbp", Capabilities: []string{"macos"}, LastSeen: now.Add(-48 * time.Hour)}
	item := Item{ID: 14, Stage: Build, Resources: []string{"emulator", "macos"}}
	cases := []struct {
		name    string
		it      Item
		want    []string
		runners []RunnerSeen
		code    string
	}{
		{"#14: drop macos, devbox offers emulator", item, []string{"emulator"}, []RunnerSeen{devbox, gone}, ""},
		{"none is a narrowing too", item, nil, []RunnerSeen{devbox}, ""},
		{"widening is the user's", item, []string{"emulator", "gpu"}, []RunnerSeen{devbox}, CodeLimit},
		{"a new resource is the user's", item, []string{"gpu"}, []RunnerSeen{devbox}, CodeLimit},
		{"same set is no narrowing", item, []string{"macos", "emulator"}, []RunnerSeen{devbox}, CodeInvalidField},
		{"still unservable", item, []string{"macos"}, []RunnerSeen{devbox, gone}, CodeLimit},
		{"already servable", Item{ID: 1, Stage: Build, Resources: []string{"emulator"}}, nil, []RunnerSeen{devbox}, CodeInvalidField},
		{"triage sets them", Item{ID: 1, Stage: Triage, Resources: []string{"macos"}}, nil, []RunnerSeen{devbox}, CodeWrongStage},
		{"closed", Item{ID: 1, Stage: Closed, Resources: []string{"macos"}}, nil, []RunnerSeen{devbox}, CodeWrongStage},
	}
	for _, tc := range cases {
		err := CheckNarrowResources(tc.it, tc.want, tc.runners, now)
		if code(err) != tc.code {
			t.Errorf("%s: got %v, want code %q", tc.name, err, tc.code)
		}
	}
}

func TestCheckUnstickRebuild(t *testing.T) {
	nyVerify := Item{Stage: NeedsYou, ReturnStage: Build, HeadSHA: "abc1234", Question: "verify failed twice"}
	nyCI := Item{Stage: NeedsYou, ReturnStage: Land, HeadSHA: "abc1234", Question: "CI failed on `abc1234`: test"}
	cases := []struct {
		name    string
		it      Item
		cause   string
		outcome Outcome
		rebuilt []string
		code    string
	}{
		{"verify failure, runner setup", nyVerify, RebuildRunnerSetup, VerifyFailed, nil, ""},
		{"red CI, red main", nyCI, RebuildRedMain, "", nil, ""},
		{"once per head", nyCI, RebuildRedMain, "", []string{"abc1234"}, CodeLimit},
		{"another head was rebuilt", nyCI, RebuildRedMain, "", []string{"0000000"}, ""},
		{"a product question is the user's", Item{Stage: NeedsYou, ReturnStage: Build, Question: "which wording?"}, RebuildRedMain, Question, nil, CodeWrongStage},
		{"triage's question has no build", Item{Stage: NeedsYou, ReturnStage: Triage, Question: "CI failed on x"}, RebuildRedMain, "", nil, CodeWrongStage},
		{"not needs_you", Item{Stage: Build}, RebuildRedMain, "", nil, CodeWrongStage},
		{"unknown cause", nyCI, "flaky", "", nil, CodeInvalidField},
	}
	for _, tc := range cases {
		err := CheckUnstickRebuild(tc.it, tc.cause, tc.outcome, tc.rebuilt)
		if code(err) != tc.code {
			t.Errorf("%s: got %v, want code %q", tc.name, err, tc.code)
		}
	}
}

func TestApplyKeep(t *testing.T) {
	ny := Item{ID: 3, Stage: NeedsYou, ReturnStage: Build, Question: DependencyClosedQuestion(2)}
	for _, tc := range []struct {
		it   Item
		kind string
		code string
	}{
		{ny, "dependency_closed", ""},
		{ny, "wait_pr_closed", ""},
		{ny, "advanced", CodeWrongStage}, // another question is the user's
		{Item{ID: 3, Stage: Build}, "dependency_closed", CodeWrongStage},
	} {
		tr, err := ApplyKeep(tc.it, tc.kind, "#2 was a duplicate")
		if code(err) != tc.code {
			t.Errorf("%s %s: %v, want %q", tc.it.Stage, tc.kind, err, tc.code)
		}
		if err == nil && (tr.To != Build || tr.Kind != KindKept) {
			t.Errorf("transition %+v", tr)
		}
	}
}

func TestUnmoved(t *testing.T) {
	since := t0
	for _, tc := range []struct {
		after time.Duration
		want  bool
	}{{UnmovedAfter - time.Second, false}, {UnmovedAfter, true}, {9 * time.Hour, true}} {
		if got := Unmoved(since, since.Add(tc.after)); got != tc.want {
			t.Errorf("after %s: got %v", tc.after, got)
		}
	}
	if Unmoved(time.Time{}, t0) {
		t.Error("zero since is not unmoved")
	}
	if got := UnmovedHours(since, since.Add(9*time.Hour+59*time.Minute)); got != 9 {
		t.Errorf("hours: got %d", got)
	}
}
