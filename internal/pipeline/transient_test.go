package pipeline

import (
	"testing"
	"time"
)

// Real messages from the stops of 2026-10-14..26 (hosts and paths as recorded).
func TestTransientClass(t *testing.T) {
	cases := []struct{ msg, want string }{
		{"land could not read the PR's state: gh pr view: exit status 1: HTTP 504: 504 Gateway Timeout (https://api.github.com/graphql)", "network"},
		{"land could not read the PR's state: git fetch --no-tags --prune -q origin: exit status 128: fatal: unable to access 'https://github.com/alexberardi/jarvis-server.git/': Failed to connect to github.com:443 after 133329 ms: Could not connect to server", "network"},
		{"the runner could not prepare the run: git fetch --no-tags --prune -q origin: exit status 128: fatal: unable to access 'https://github.com/alexberardi/jarvis-loop.git/': Could not resolve host: github.com", "network"},
		{"the runner could not prepare the run: git config remote.origin.url https://github.com/alexberardi/jarvis-server.git: exit status 255: error: could not lock config file config: File exists", "git_lock"},
		{"the runner's verify did not run: verify \"mobile screenshots\": checking out alexberardi/jarvis-server: git config remote.origin.url https://github.com/alexberardi/jarvis-server.git: exit status 255: error: could not lock config file config: File exists. Last output: fixed", "git_lock"},
		{"out of memory: the build agent session peaked at 7.9 GiB (limit 7.5 GiB); the runner's memory cap killed it. Last output: done", "oom"},
		{"the run's time cap cut verify short: verify \"admin UI screenshots\" ran into it; the build's result is kept for the next run. Last output: done", "verify_cap"},
		{"the runner's verify did not run: the run's time cap cut verify short: no time left for verify \"e2e\"", "verify_cap"},
		// Not transient: they need a decision or a fix, not another try.
		{"the agent exited (code 1) without a usable .loop/result.json (x). Last output: out of memory: whatever", ""},
		{"the runner could not push loop/258-x: git push -q --no-verify origin refs/heads/loop/258-x:refs/heads/loop/258-x: exit status 1: To https://github.com/alexberardi/jarvis-server.git  ! [rejected]        loop/258-x -> loop/258-x (non-fast-forward)", ""},
		{"the runner could not prepare the run: loop/1-x in the runner's mirror and on the remote have diverged; reconcile them by hand", ""},
		{"the agent exited (code 0) without a usable .loop/result.json (lstat x: no such file or directory). Last output: the probe makes `lock` ignore ctx; could not lock config file, 504 Gateway Timeout", ""},
		{"the run hit the time cap (90 minutes); work so far is on loop/1-x", ""},
		{"runner devbox has no repo \"alexberardi/jarvis-command-sdk\" configured", ""},
	}
	for _, c := range cases {
		if got := TransientClass(c.msg); got != c.want {
			t.Errorf("TransientClass(%.80q) = %q, want %q", c.msg, got, c.want)
		}
	}
}

func TestAutoRetry(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	before := Item{ID: 1, Stage: Build, ReturnStage: "", Question: ""}
	failed := func() Transition {
		it := toNeedsYou(before, Build, "could not resolve host")
		return Transition{Item: it, From: Build, To: NeedsYou, Outcome: Failed, Kind: "advanced", Data: map[string]any{}}
	}
	tr, ok := AutoRetry(failed(), before, "network", 0, now)
	if !ok || tr.To != Build || tr.Item.Stage != Build || tr.Kind != KindAutoRetried || tr.Item.Question != "" {
		t.Fatalf("first: ok=%v %+v", ok, tr)
	}
	if !tr.Item.NotBefore.Equal(now.Add(2*time.Minute)) || !tr.Item.Deferred(now) || tr.Item.Deferred(now.Add(2*time.Minute)) {
		t.Fatalf("not before %v", tr.Item.NotBefore)
	}
	if tr.Data["attempt"] != 1 || tr.Data["class"] != "network" {
		t.Fatalf("data %v", tr.Data)
	}
	if tr, ok := AutoRetry(failed(), before, "network", 1, now); !ok || !tr.Item.NotBefore.Equal(now.Add(10*time.Minute)) {
		t.Fatalf("second: ok=%v %v", ok, tr.Item.NotBefore)
	}
	// The third failure in a row goes to needs_you, as do non-transient ones and other outcomes.
	if tr, ok := AutoRetry(failed(), before, "network", AutoRetries, now); ok || tr.To != NeedsYou {
		t.Fatalf("third retried: %+v", tr)
	}
	// A memory-cap kill is retried once (#58): the same limit likely kills it again.
	if tr, ok := AutoRetry(failed(), before, ClassOOM, 0, now); !ok || tr.Data["note"] != "transient oom failure 1 of 2: retrying after 2m0s" {
		t.Fatalf("first oom: ok=%v %v", ok, tr.Data)
	}
	if _, ok := AutoRetry(failed(), before, ClassOOM, 1, now); ok {
		t.Fatal("a second oom in a row was retried")
	}
	if _, ok := AutoRetry(failed(), before, "", 0, now); ok {
		t.Fatal("a failure with no class was retried")
	}
	q := failed()
	q.Outcome = Question
	if _, ok := AutoRetry(q, before, "network", 0, now); ok {
		t.Fatal("a question was retried")
	}
}
