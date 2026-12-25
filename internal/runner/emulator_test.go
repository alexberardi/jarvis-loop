package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// Two emulator items run at once on one runner (#145): the second's harness command waits for the
// first's to end, the wait counts as lock wait (off the cap) and shows as waiting for the
// emulator; a command of an item that needs no emulator never waits; a withdrawn client stops
// the wait.
func TestHarnessEmulatorLock(t *testing.T) {
	g := newRig(t, fakeclaude.Good)
	emu := []string{pipeline.ResourceEmulator}
	first := &run{item: Item{ID: 1, Resources: emu}, done: make(chan struct{})}
	second := &run{item: Item{ID: 2, Resources: emu}, done: make(chan struct{})}
	plain := &run{item: Item{ID: 3}, done: make(chan struct{})}

	release, err := g.r.holdEmulator(first, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(g.r.Cfg.VerifyLock), "emulator.lock")); err != nil {
		t.Fatalf("the lock is not beside the verify lock: %v", err)
	}
	// No emulator: no lock, no wait.
	if rel, err := g.r.holdEmulator(plain, nil); err != nil {
		t.Fatal(err)
	} else {
		rel()
	}

	got := make(chan func(), 1)
	go func() {
		rel, err := g.r.holdEmulator(second, nil)
		if err != nil {
			t.Error(err)
		}
		got <- rel
	}()
	for !second.waitingForEmulator() {
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(g.logs.String(), "waiting for the emulator") {
		t.Error("the wait is not logged")
	}
	g.clk.Advance(3 * time.Minute)
	select {
	case <-got:
		t.Fatal("the second command got the emulator while the first held it")
	case <-time.After(50 * time.Millisecond):
	}
	if note := second.agentNote(4); note != "waiting for the emulator" {
		t.Errorf("running note %q", note)
	}
	release()
	rel2 := <-got
	if second.waitingForEmulator() {
		t.Error("still waiting after the lock was taken")
	}
	if w := second.lockWaitS(g.clk.Now()); w != 3*60 {
		t.Errorf("lock wait %ds, want 180", w)
	}
	if note := second.agentNote(4); note != "agent running: 4 tool calls" {
		t.Errorf("running note after the wait %q", note)
	}

	// The second holds it now: a third emulator command's client withdraws while it waits.
	gone := make(chan struct{})
	errc := make(chan error, 1)
	go func() {
		_, err := g.r.holdEmulator(first, gone)
		errc <- err
	}()
	for !first.waitingForEmulator() {
		time.Sleep(5 * time.Millisecond)
	}
	close(gone)
	if err := <-errc; err == nil {
		t.Fatal("a withdrawn wait took the lock")
	}
	rel2()
	// The abandoned wait does not keep the lock once it is free.
	rel3, err := g.r.holdEmulator(second, nil)
	if err != nil {
		t.Fatal(err)
	}
	rel3()
}
