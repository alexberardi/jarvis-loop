package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

func TestValidateQA(t *testing.T) {
	ev := `"evidence": [{"file": "evidence/qa.mp4", "label": "the check"}]`
	for _, c := range []struct {
		raw, err string
	}{
		{`{"outcome": "verified", "summary": "the alarm rang", ` + ev + `}`, ""},
		{`{"outcome": "verified", "summary": "the alarm rang"}`, "evidence is required"},
		{`{"outcome": "verified", ` + ev + `}`, "summary is required"},
		{`{"outcome": "approved", "summary": "x", ` + ev + `}`, "not an outcome of qa"},
		{`{"outcome": "reopen", "summary": "no sound", ` + ev + `}`, "failing_step"},
		{`{"outcome": "reopen", "summary": "no sound", "failing_step": "3. it rang silently", ` + ev + `}`, ""},
		{`{"outcome": "needs_user", "summary": "s", "category": "too_hard", "reason": "r", ` + ev + `}`, "category must be one of"},
		{`{"outcome": "needs_user", "summary": "s", "category": "by_ear", ` + ev + `}`, "reason"},
		{`{"outcome": "needs_user", "summary": "s", "category": "by_ear", "reason": "the chime", ` + ev + `}`, ""},
		{`{"outcome": "verified", "summary": "s", "category": "by_ear", ` + ev + `}`, "not part of outcome"},
	} {
		_, err := ValidateQA([]byte(c.raw))
		if c.err == "" && err != nil || c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%s: got %v, want %q", c.raw, err, c.err)
		}
	}
}

// The QA brief has the ask and the merge, never the builder's summary; the staging target names
// the URL's variable and the env file's, never values.
func TestQABrief(t *testing.T) {
	it := Item{ID: 9, Title: "repeat alarms", Ask: "alarms can repeat weekly", PR: 12, MergeSHA: "0123456789abcdef0123456789abcdef01234567",
		Summary: "BUILDER: I made it perfect", Feature: "alarms"}
	r := RunInfo{Slug: "o/jarvis-server", Base: "main", PR: 12, HeadSHA: it.MergeSHA, Harness: &HarnessConfig{Up: "up", Down: "down"}}
	b := Brief(StageQA, it, r)
	for _, want := range []string{"# QA stage", "alarms can repeat weekly", "Merged: PR #12", "dev-box sandbox", `"outcome": "needs_user"`, "judgement"} {
		if !strings.Contains(b, want) {
			t.Errorf("brief lacks %q", want)
		}
	}
	if strings.Contains(b, "BUILDER") {
		t.Fatal("the builder's summary leaked into the QA brief")
	}
	r.QATarget = &QATarget{Kind: QATargetStaging, URLEnv: "JARVIS_STAGING_URL", EnvFile: "/secret/staging.env", VersionPath: "/health"}
	s := Brief(StageQA, it, r)
	if !strings.Contains(s, "QA target: staging") || !strings.Contains(s, "$JARVIS_STAGING_URL/health") || !strings.Contains(s, "qa-9-") ||
		strings.Contains(s, "/secret/staging.env") {
		t.Fatalf("staging brief:\n%s", s)
	}
	// A mobile item: the e2e lane of the harness's repo, with its own emulator, never adb.
	mob := it
	mob.Resources = []string{"emulator"}
	m := Brief(StageQA, mob, RunInfo{Slug: "o/jarvis-node-mobile", Base: "main", Harness: &HarnessConfig{Repo: "o/jarvis-server", Up: "up", Down: "down"}})
	for _, want := range []string{"emulator of this run's own", "`o/jarvis-server`'s e2e lane", `scripts/e2e mobile --name "$LOOP_SANDBOX" --mobile-repo "$LOOP_WORKTREE"`,
		"add `.maestro/qa-9.yaml` and commit it", `--record "$LOOP_EVIDENCE_DIR/rec"`, "`adb` is refused"} {
		if !strings.Contains(m, want) {
			t.Errorf("mobile brief lacks %q:\n%s", want, m)
		}
	}
	if strings.Contains(b, "yours to check first") {
		t.Fatal("manual looks without a proof")
	}
	// #41: the proof's manual looks are the QA agent's to check first.
	withLooks := it
	withLooks.Proof, _ = pipeline.ParseProof(`[{"kind":"manual","look":"judgement: the Repeat toggle reads well"}]`, pipeline.ProofByBuild)
	if l := Brief(StageQA, withLooks, r); !strings.Contains(l, "yours to check first") || !strings.Contains(l, "`judgement: the Repeat toggle reads well`") {
		t.Fatalf("looks brief:\n%s", l)
	}
	if StaticBrief(StageQA) != StaticBrief(StageQA) || !strings.HasPrefix(b, StaticBrief(StageQA)) {
		t.Fatal("the QA brief does not start with its static part")
	}
}

// QA commits its Maestro flow locally (the e2e lane plays HEAD's flows); triage, review and the
// rest stay read-only, and build commits as before.
func TestReadOnlyStages(t *testing.T) {
	for stage, want := range map[string]bool{StageBuild: false, StageQA: false, StageTriage: true, StageReview: true, StageLand: true} {
		if got := readOnlyStage(stage); got != want {
			t.Errorf("readOnlyStage(%s) = %v, want %v", stage, got, want)
		}
	}
}

func TestQATargetConfig(t *testing.T) {
	body := strings.Replace(cfgBody, `"name"`, `"stages":["build","qa"],"qa_target":{"jarvis-server":{"kind":"staging","url_env":"JARVIS_STAGING_URL","env_file":"~/staging.env"}},"name"`, 1)
	c, err := LoadConfig(writeCfg(t, body, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	tg := c.QATargetFor("jarvis-server")
	if tg.Kind != QATargetStaging || tg.VersionPath != "/health" || !strings.HasPrefix(tg.EnvFile, Home()) || !slices.Contains(c.Secrets(), tg.EnvFile) {
		t.Fatalf("target %+v secrets %v", tg, c.Secrets())
	}
	if env := qaEnv(tg); !slices.Contains(env, "LOOP_QA_URL_VAR=JARVIS_STAGING_URL") || !slices.Contains(env, "LOOP_QA_ENV_FILE="+tg.EnvFile) {
		t.Fatalf("env %v", env)
	}
	if got := c.QATargetFor("nope").Kind; got != QATargetSandbox {
		t.Fatalf("default target %q", got)
	}
	if slices.Contains(mustConfig(t, cfgBody).Stages, StageQA) {
		t.Fatal("qa is on by default")
	}
	for _, bad := range []string{
		`"qa_target":{"jarvis-server":{"kind":"prod"}}`,
		`"qa_target":{"jarvis-server":{"kind":"staging"}}`,
		`"qa_target":{"nope":{"kind":"sandbox"}}`,
	} {
		if _, err := LoadConfig(writeCfg(t, strings.Replace(cfgBody, `"name"`, bad+`,"name"`, 1), 0o600)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
}

func mustConfig(t *testing.T, body string) *Config {
	t.Helper()
	c, err := LoadConfig(writeCfg(t, body, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A mobile QA run reaches the emulator through the repo's harness (jarvis-server's e2e lane);
// without one it fails before the agent starts.
func TestQAEmulatorRoute(t *testing.T) {
	r := &Runner{}
	ru := &run{stage: StageQA, item: Item{ID: 4, Resources: []string{"emulator"}}, repoKey: "mobile",
		repo: RepoConfig{Slug: "o/jarvis-node-mobile", Harness: &HarnessConfig{Repo: "o/jarvis-server", Up: "up", Down: "down"}}}
	if err := r.emulatorRoute(ru); err != nil {
		t.Fatalf("with the harness: %v", err)
	}
	ru.repo.Harness = nil
	if err := r.emulatorRoute(ru); err == nil || !strings.Contains(err.Error(), "no harness") {
		t.Fatalf("without a harness: %v", err)
	}
}

// #272: a refused QA result names every problem at once, the evidence folder's too, so the one
// retry can fix them all (it used to hear of one, fix it, and trip the next).
func TestQARefusalNamesEveryError(t *testing.T) {
	_, err := ValidateQA([]byte(`{"outcome": "reopen", "summary": "", "evidence": [{"file": "evidence/shots/a.png"}, {"file": "evidence/rec/b.mp4"}]}`))
	for _, want := range []string{"summary is required", "failing_step", `"evidence/shots/a.png" must name a file directly`, `"evidence/rec/b.mp4" must name`} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v lacks %q", err, want)
		}
	}
	loop := t.TempDir()
	dir := filepath.Join(loop, "evidence")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := range MaxEvidenceFiles + 1 {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("s%02d.png", i)), []byte("x"), 0o644)
	}
	os.WriteFile(filepath.Join(dir, "big.png"), make([]byte, MaxEvidenceBytes+1), 0o644)
	_, _, err = EvidenceFiles(loop)
	for _, want := range []string{"evidence big.png is", "has 22 files; at most 20"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v lacks %q", err, want)
		}
	}
}
