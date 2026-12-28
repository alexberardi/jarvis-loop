package runner

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
)

// A staging QA run's env file is closed to the agent's own tools, but a harness command it runs
// may still print it (`cat "$LOOP_QA_ENV_FILE"`): the runner takes the file's values out of the
// harness's output and logs and out of the run's text evidence and verdict.

// minSecretLen: shorter values (a port, "true") are too common to take out of output.
const minSecretLen = 6

// envFileSecrets are the values in a KEY=value env file worth hiding (none when unreadable).
func envFileSecrets(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		_, v, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if len(v) >= minSecretLen {
			out = append(out, v)
		}
	}
	return out
}

// qaSecrets are the values a QA run's output must not show: its staging env file's.
func qaSecrets(t QATarget) []string {
	if t.Kind != QATargetStaging || t.EnvFile == "" {
		return nil
	}
	return envFileSecrets(t.EnvFile)
}

// runSecrets are the values run's reports must not carry: a QA run's env file values, a
// staging-journey run's google-journey.env values, else none.
func runSecrets(ru *run) []string {
	if ru.googleEnv != "" {
		return envFileSecrets(ru.googleEnv)
	}
	if ru.stage != StageQA {
		return nil
	}
	return qaSecrets(ru.cfg.QATargetFor(ru.repoKey))
}

func redactValues(s string, vals []string) string {
	for _, v := range vals {
		s = strings.ReplaceAll(s, v, redacted)
	}
	return s
}

// redactWriter writes whole lines with vals taken out (an env value has no newline); Close writes
// the rest. Safe for concurrent writers.
type redactWriter struct {
	mu   sync.Mutex
	w    io.Writer
	vals [][]byte
	buf  []byte
}

// maxRedactLine: a longer line without a newline is written as it is so far.
// shortcut: a value split across that boundary is not caught; fine for logs, upgrade if ever seen.
const maxRedactLine = 64 << 10

func newRedactWriter(w io.Writer, vals []string) *redactWriter {
	rw := &redactWriter{w: w}
	for _, v := range vals {
		rw.vals = append(rw.vals, []byte(v))
	}
	return rw
}

func (rw *redactWriter) Write(p []byte) (int, error) {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	rw.buf = append(rw.buf, p...)
	cut := bytes.LastIndexByte(rw.buf, '\n') + 1
	if len(rw.buf) > maxRedactLine {
		cut = len(rw.buf)
	}
	if cut > 0 {
		if err := rw.emit(rw.buf[:cut]); err != nil {
			return 0, err
		}
		rw.buf = append(rw.buf[:0], rw.buf[cut:]...)
	}
	return len(p), nil
}

func (rw *redactWriter) emit(b []byte) error {
	for _, v := range rw.vals {
		b = bytes.ReplaceAll(b, v, []byte(redacted))
	}
	_, err := rw.w.Write(b)
	return err
}

// Flush writes what is buffered.
func (rw *redactWriter) Flush() error {
	rw.mu.Lock()
	defer rw.mu.Unlock()
	if len(rw.buf) == 0 {
		return nil
	}
	err := rw.emit(rw.buf)
	rw.buf = rw.buf[:0]
	return err
}

// redactFile is an open log file behind a redactWriter.
type redactFile struct {
	*redactWriter
	f *os.File
}

func (r redactFile) Close() error {
	err := r.Flush()
	if cerr := r.f.Close(); err == nil {
		err = cerr
	}
	return err
}

// redactEvidence takes vals out of the text files among files, in place; binary ones (video,
// images) are left as they are.
func redactEvidence(files []EvidenceFile, vals []string) error {
	if len(vals) == 0 {
		return nil
	}
	for i, f := range files {
		b, err := os.ReadFile(f.Path)
		if err != nil {
			return err
		}
		if ct := http.DetectContentType(b); !strings.HasPrefix(ct, "text/") && !strings.Contains(ct, "json") {
			continue
		}
		if s := redactValues(string(b), vals); s != string(b) {
			if err := os.WriteFile(f.Path, []byte(s), 0o644); err != nil {
				return err
			}
			files[i].Size = int64(len(s))
		}
	}
	return nil
}
