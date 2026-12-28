package runner

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// A report.json as jarvis-server's scripts/lib/e2e_report.py writes it (docs/dev/e2e.md, schema 1).
const e2eReport = `{
  "schema": 1, "run": "20261018-101500-abc123", "status": "failed",
  "started_at": "2026-10-18T10:15:00-04:00", "finished_at": "2026-10-18T10:19:00-04:00",
  "sandbox": "loop-reg-3", "filter": null,
  "git": {"sha": "0123456789abcdef0123456789abcdef01234567", "branch": "HEAD", "dirty": false},
  "counts": {"total": 4, "passed": 1, "failed": 2, "skipped": 1},
  "suites": {
    "web": {"status": "failed", "exit_code": 1, "error": null, "duration_ms": 87400},
    "mobile": {"status": "error", "exit_code": 2, "error": "the emulator did not boot", "duration_ms": 0}
  },
  "tests": [
    {"suite": "web", "id": "a", "title": "inbox.spec.ts › deleting removes the item", "file": "tests/inbox.spec.ts", "line": 32,
     "status": "passed", "duration_ms": 600, "error": null, "screenshots": [], "trace": null, "console_errors": []},
    {"suite": "web", "id": "b", "title": "login.spec.ts › a wrong password is refused", "file": "tests/login.spec.ts", "line": 9,
     "status": "failed", "duration_ms": 1900, "error": "expect(locator).toHaveText(expected)\nExpected: \"Wrong password\"",
     "screenshots": ["web/artifacts/login-b/test-failed-1.png", "web/artifacts/login-b/test-failed-2.png"], "trace": "web/artifacts/login-b/trace.zip", "console_errors": []},
    {"suite": "mobile", "id": "c", "title": "Pairing", "file": ".maestro/pairing.yaml", "line": 1,
     "status": "timedOut", "duration_ms": 30000, "error": "timed out", "screenshots": ["../../etc/passwd"], "trace": null, "console_errors": []},
    {"suite": "mobile", "id": "d", "title": "Biometric login", "file": ".maestro/biometric-login.yaml", "line": 1, "status": "skipped",
     "duration_ms": 0, "error": null, "screenshots": [], "trace": null, "console_errors": [], "skip_reason": "no enrollment"}
  ]
}`

func TestParseE2EReport(t *testing.T) {
	rep, err := ParseE2EReport([]byte(e2eReport))
	if err != nil {
		t.Fatal(err)
	}
	if rep.Run != "20261018-101500-abc123" || rep.Git.SHA[:7] != "0123456" || len(rep.Tests) != 4 {
		t.Fatalf("report %+v", rep)
	}
	if got := rep.SuiteErrors(); got != "suite mobile: the emulator did not boot" {
		t.Fatalf("suite errors %q", got)
	}
	tests, shots := rep.RegressionTests(map[string]string{"web": "o/server", "mobile": "o/mobile"})
	if len(tests) != 4 {
		t.Fatalf("tests %+v", tests)
	}
	login := tests[1]
	if login.Status != "failed" || login.Screenshot != "2-test-failed-1.png" || login.Repo != "o/server" ||
		!strings.Contains(login.Error, "Wrong password") || login.MS != 1900 || login.Line != 9 {
		t.Fatalf("the failure %+v", login)
	}
	if shots["2-test-failed-1.png"] != "web/artifacts/login-b/test-failed-1.png" || len(shots) != 1 {
		t.Fatalf("shots %v (a path out of the run dir is never uploaded)", shots)
	}
	if tests[2].Screenshot != "" || tests[2].Repo != "o/mobile" || tests[0].Screenshot != "" || tests[3].Error != "" {
		t.Fatalf("others %+v", tests)
	}

	if _, err := ParseE2EReport([]byte(`{"schema": 2}`)); err == nil {
		t.Fatal("schema 2 accepted")
	}
	if _, err := ParseE2EReport([]byte(`not json`)); err == nil {
		t.Fatal("garbage accepted")
	}
}

func TestRegressionCommand(t *testing.T) {
	for _, tc := range []struct{ suite, mobile, want string }{
		{"web", "/w/R3-mobile", "scripts/e2e web --name 'loop-reg-3'"},
		{"mobile", "/w/R3-mobile", "scripts/e2e mobile --name 'loop-reg-3' --mobile-repo '/w/R3-mobile'"},
		{"all", "", "scripts/e2e all --name 'loop-reg-3'"},
	} {
		if got := RegressionCommand(tc.suite, "loop-reg-3", tc.mobile); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.suite, got, tc.want)
		}
	}
}

func TestLatestE2EReport(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := latestE2EReport(dir); err == nil {
		t.Fatal("no report found one")
	}
	for _, run := range []string{"20261018-090000-aaaaaa", "20261018-100000-bbbbbb"} {
		os.MkdirAll(filepath.Join(dir, ".e2e", run), 0o755)
		os.WriteFile(filepath.Join(dir, ".e2e", run, "report.json"), []byte(run), 0o644)
	}
	runDir, raw, err := latestE2EReport(dir)
	if err != nil || filepath.Base(runDir) != "20261018-100000-bbbbbb" || string(raw) != "20261018-100000-bbbbbb" {
		t.Fatalf("%s %s %v", runDir, raw, err)
	}
}

// A screenshot is uploaded only when it resolves to a regular file inside the run dir: a symlink
// anywhere on its path (the file or a directory) that leads out of it is refused.
func TestRunDirShot(t *testing.T) {
	run, outside := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(run, "web", "a"), 0o755)
	os.WriteFile(filepath.Join(run, "web", "a", "shot.png"), []byte("png"), 0o644)
	os.WriteFile(filepath.Join(outside, "secret.png"), []byte("secret"), 0o644)
	os.Symlink(outside, filepath.Join(run, "web", "out"))
	os.Symlink(filepath.Join(outside, "secret.png"), filepath.Join(run, "web", "link.png"))
	os.Symlink(filepath.Join(run, "web", "a", "shot.png"), filepath.Join(run, "web", "inside.png"))
	if p, err := runDirShot(run, "web/a/shot.png"); err != nil || filepath.Base(p) != "shot.png" {
		t.Fatalf("a shot in the run dir: %q %v", p, err)
	}
	if _, err := runDirShot(run, "web/inside.png"); err != nil {
		t.Fatalf("a link that stays in the run dir: %v", err)
	}
	for _, rel := range []string{"web/out/secret.png", "web/link.png", "web/a", "web/missing.png"} {
		if p, err := runDirShot(run, rel); err == nil {
			t.Errorf("%s was uploadable as %s", rel, p)
		}
	}
}

func TestRegressionConfig(t *testing.T) {
	two := strings.Replace(cfgBody, `}}}`, `},"jarvis-node-mobile":{"remote":"https://github.com/alexberardi/jarvis-node-mobile.git","slug":"alexberardi/jarvis-node-mobile"}}`, 1)
	ok := strings.Replace(two, `"name"`, `"stages":["build","regression"],"regression":{"repo":"jarvis-server","mobile_repo":"jarvis-node-mobile"},"name"`, 1)
	c, err := LoadConfig(writeCfg(t, ok+"}", 0o600))
	if err != nil {
		t.Fatal(err)
	}
	if c.Regression.Timeout() != DefaultRegressionTimeout {
		t.Fatalf("timeout %s", c.Regression.Timeout())
	}
	// A web-only runner needs no mobile repo; one that takes mobile runs does.
	web := strings.Replace(two, `"name"`, `"stages":["regression"],"regression":{"repo":"jarvis-server"},"name"`, 1)
	if _, err := LoadConfig(writeCfg(t, web+"}", 0o600)); err != nil {
		t.Fatalf("web only: %v", err)
	}
	for name, body := range map[string]string{
		"stage without the section": strings.Replace(two, `"name"`, `"stages":["regression"],"name"`, 1),
		"unknown repo":              strings.Replace(two, `"name"`, `"stages":["regression"],"regression":{"repo":"server"},"name"`, 1),
		"unknown mobile repo":       strings.Replace(two, `"name"`, `"regression":{"repo":"jarvis-server","mobile_repo":"mobile"},"name"`, 1),
		"timeout past loopd's cap":  strings.Replace(two, `"name"`, `"regression":{"repo":"jarvis-server","timeout":"4h"},"name"`, 1),
		"emulator without mobile":   strings.Replace(strings.Replace(two, `["gpu"]`, `["emulator"]`, 1), `"name"`, `"stages":["regression"],"regression":{"repo":"jarvis-server"},"name"`, 1),
	} {
		if _, err := LoadConfig(writeCfg(t, body+"}", 0o600)); err == nil || !strings.Contains(err.Error(), "regression") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// #251: staging-journey runs scripts/e2e's journey lane on the run's own sandbox name, which the
// lane refuses when it holds "staging", and never with the app's checkout.
func TestRegressionCommandJourney(t *testing.T) {
	got := RegressionCommand(pipeline.SuiteJourney, "loop-reg-3", "/w/R3-mobile")
	if got != "scripts/e2e journey --name 'loop-reg-3'" {
		t.Fatalf("%q", got)
	}
	if strings.Contains(strings.SplitN(got, "--name", 2)[1], "staging") {
		t.Fatalf("the sandbox name holds staging: %q", got)
	}
}

// #251: the journey's env file defaults to the one `loop google-consent` writes, is masked in
// every fence and closed to agents; a staging-journey run's secrets are its values.
func TestRegressionGoogleEnv(t *testing.T) {
	two := strings.Replace(cfgBody, `}}}`, `}}`, 1)
	body := strings.Replace(two, `"name"`, `"stages":["regression"],"regression":{"repo":"jarvis-server"},"name"`, 1)
	c, err := LoadConfig(writeCfg(t, body+"}", 0o600))
	if err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(Home(), ".config", "jarvis-loop", "google-journey.env")
	if c.Regression.GoogleEnv != def {
		t.Fatalf("google_env %q, want %q", c.Regression.GoogleEnv, def)
	}
	own := filepath.Join(t.TempDir(), "g.env")
	body = strings.Replace(two, `"name"`, `"stages":["regression"],"regression":{"repo":"jarvis-server","google_env":"`+own+`"},"name"`, 1)
	if c, err = LoadConfig(writeCfg(t, body+"}", 0o600)); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(c.VerifyMask, own) || !slices.Contains(c.Secrets(), own) || !slices.Contains(c.Protected(), own) {
		t.Fatalf("%s is not masked and closed: mask %v", own, c.VerifyMask)
	}
	os.WriteFile(own, []byte("GOOGLE_REFRESH_TOKEN=1//refresh-SECRET\nGOOGLE_CLIENT_SECRET='client-SECRET'\nX=ab\n"), 0o600)
	got := runSecrets(&run{stage: StageRegression, googleEnv: own, cfg: c})
	if !slices.Equal(got, []string{"1//refresh-SECRET", "client-SECRET"}) {
		t.Fatalf("secrets %v", got)
	}
	if runSecrets(&run{stage: StageRegression, cfg: c}) != nil {
		t.Fatal("a run without the file has secrets")
	}
}

// #251: a staging-journey run's report carries none of google-journey.env's values, in the files
// it uploads or in the tests it reports; a missing report.md is no error.
func TestRedactReport(t *testing.T) {
	run := t.TempDir()
	report := `{"schema": 1, "run": "r", "tests": [{"suite": "journey", "id": "1", "title": "t", "status": "failed", "error": "token 1//refresh-SECRET refused"}]}`
	os.WriteFile(filepath.Join(run, "report.json"), []byte(report), 0o644)
	raw, err := redactReport(run, []byte(report), []string{"1//refresh-SECRET"})
	if err != nil {
		t.Fatal(err)
	}
	onDisk, _ := os.ReadFile(filepath.Join(run, "report.json"))
	for _, b := range [][]byte{raw, onDisk} {
		if strings.Contains(string(b), "refresh-SECRET") || !strings.Contains(string(b), "token "+redacted+" refused") {
			t.Fatalf("not redacted: %s", b)
		}
	}
	if got, err := redactReport(run, []byte("x"), nil); err != nil || string(got) != "x" {
		t.Fatalf("no secrets: %q %v", got, err)
	}
}
