package runner

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
