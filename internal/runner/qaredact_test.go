package runner

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

func TestQARedact(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, "staging-qa.env")
	os.WriteFile(env, []byte("# staging\nJARVIS_STAGING_URL=https://staging.example:17710\nexport QA_PASSWORD='hunter2hunter2'\nQA_USER=\"qa@example.com\"\nPORT=80\n"), 0o600)
	vals := qaSecrets(QATarget{Kind: QATargetStaging, EnvFile: env})
	if len(vals) != 3 {
		t.Fatalf("secrets %q", vals)
	}
	if qaSecrets(QATarget{Kind: QATargetSandbox}) != nil {
		t.Error("a sandbox target has secrets")
	}
	printed := "$ cat \"$LOOP_QA_ENV_FILE\"\nJARVIS_STAGING_URL=https://staging.example:17710\nexport QA_PASSWORD='hunter2hunter2'\nQA_USER=\"qa@example.com\"\nPORT=80\n"

	// The harness's answer to the agent, written in pieces that split a value.
	var out bytes.Buffer
	w := newRedactWriter(&out, vals)
	for i := 0; i < len(printed); i += 7 {
		w.Write([]byte(printed[i:min(i+7, len(printed))]))
	}
	w.Write([]byte("no newline hunter2hunter2"))
	w.Flush()
	got := out.String()
	for _, v := range vals {
		if strings.Contains(got, v) {
			t.Errorf("answer shows %q:\n%s", v, got)
		}
	}
	if !strings.Contains(got, "PORT=80") || !strings.HasSuffix(got, "no newline "+redacted) {
		t.Errorf("answer:\n%s", got)
	}

	// The session's log files.
	logs, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer logs.Close()
	s := &harnessSession{logs: logs, secrets: vals}
	lf, err := s.logFile("cat env")
	if err != nil {
		t.Fatal(err)
	}
	lf.Write([]byte(printed))
	lf.Write([]byte("tail hunter2hunter2"))
	lf.Close()
	b, _ := os.ReadFile(filepath.Join(dir, "1.log"))
	if strings.Contains(string(b), "hunter2hunter2") || strings.Contains(string(b), "qa@example.com") || !strings.Contains(string(b), "tail "+redacted) {
		t.Errorf("log:\n%s", b)
	}

	// Text evidence is redacted in place; a video is left alone.
	txt, mp4 := filepath.Join(dir, "steps.txt"), filepath.Join(dir, "qa.mp4")
	os.WriteFile(txt, []byte("signed in as qa@example.com\n"), 0o644)
	video := "\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom qa@example.com"
	os.WriteFile(mp4, []byte(video), 0o644)
	files := []EvidenceFile{{Name: "steps.txt", Path: txt, Size: 28}, {Name: "qa.mp4", Path: mp4}}
	if err := redactEvidence(files, vals); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(txt); string(b) != "signed in as "+redacted+"\n" || files[0].Size != int64(len(b)) {
		t.Errorf("text evidence %q (size %d)", b, files[0].Size)
	}
	if b, _ := os.ReadFile(mp4); string(b) != video {
		t.Error("the video changed")
	}
}

// A QA run whose agent saw the env file's values (a harness command wrote them where it reads):
// whatever its report path, failed or over its time cap, no value reaches loopd.
func TestQAReportRedacted(t *testing.T) {
	dir := t.TempDir()
	env := filepath.Join(dir, "staging-qa.env")
	os.WriteFile(env, []byte("QA_PASSWORD=hunter2hunter2\n"), 0o600)
	var mu sync.Mutex
	var got strings.Builder
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		mu.Lock()
		got.WriteString(req.URL.Path + " " + string(b) + "\n")
		mu.Unlock()
		w.Write([]byte("{}"))
	}))
	defer srv.Close()
	cfg := &Config{QATargets: map[string]QATarget{"srv": {Kind: QATargetStaging, URLEnv: "U", EnvFile: env}}, Repos: map[string]RepoConfig{"srv": {Slug: "o/srv"}}}
	r := &Runner{Client: &Client{Base: srv.URL, HTTP: srv.Client()}, Clock: NewFakeClock(time.Unix(0, 0)), Log: slog.New(slog.DiscardHandler)}
	wt := t.TempDir()
	os.WriteFile(filepath.Join(dir, "refusals.jsonl"), []byte(`{"rule":"r","tool":"Bash","reason":"no","target":"echo hunter2hunter2"}`+"\n"), 0o600)
	ru := &run{stage: StageQA, item: Item{ID: 3}, repoKey: "srv", cfg: cfg, wt: wt, dir: dir}
	leak := outcome{exitCode: 1, stats: streamStats{lastText: "the password is hunter2hunter2"}}
	r.fail(context.Background(), ru, leak, "failed with hunter2hunter2")
	capped := leak
	capped.reason, capped.detail = endTimeCap, "time cap (1 minutes)"
	r.report(context.Background(), ru, capped, r.Log)
	// The heartbeat's live activity: message, recent calls, to-dos.
	st := leak.stats
	st.act = liveActivity{todos: []pipeline.Todo{{Text: "sign in with hunter2hunter2", Status: "pending"}}, recent: []string{"Bash: echo hunter2hunter2"}}
	if _, err := r.Client.Heartbeat(context.Background(), "lease-1", "agent running", r.agentActivity(ru, &st)); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if s := got.String(); strings.Contains(s, "hunter2hunter2") || strings.Count(s, "/advance") != 2 || !strings.Contains(s, "guard_refused") ||
		!strings.Contains(s, "Bash: echo "+redacted) {
		t.Fatalf("reached loopd:\n%s", s)
	}
}
