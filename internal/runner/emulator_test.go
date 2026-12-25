package runner

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alexberardi/jarvis-loop/internal/fakeclaude"
	"github.com/alexberardi/jarvis-loop/internal/pipeline"
	"github.com/alexberardi/jarvis-loop/internal/store"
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

// An emulator item's verify waits while another run's harness command holds the emulator, with
// the running note saying so (#145); an item that needs no emulator verifies beside it.
func TestVerifyWaitsForTheEmulator(t *testing.T) {
	for _, need := range []bool{true, false} {
		g := newRig(t, fakeclaude.Good)
		g.passThroughFence()
		g.r.Cfg.Capabilities = []string{pipeline.ResourceEmulator}
		g.verifyRepo(VerifyStep{Name: "flows", Run: "true"})
		held, err := lockFile(g.r.Cfg.emulatorLock())
		if err != nil {
			t.Fatal(err)
		}
		if !need {
			id := g.toBuild("Add a feature")
			g.runOnce()
			held.Close()
			if d := g.item(id); d.Item.Stage != pipeline.Review || strings.Contains(g.logs.String(), waitEmulator) {
				t.Fatalf("an item with no emulator: %s; log:\n%s", d.Item.Stage, g.logs.String())
			}
			continue
		}
		id := g.toBuildNeeding("Run the flows", pipeline.ResourceEmulator)
		wait := g.runAsync()
		for i := 0; i < 600 && !strings.Contains(g.logs.String(), waitEmulator); i++ {
			time.Sleep(10 * time.Millisecond)
		}
		if !strings.Contains(g.logs.String(), waitEmulator) {
			t.Fatalf("the verify did not wait for the emulator; log:\n%s", g.logs.String())
		}
		g.clk.BlockUntil(2) // the heartbeat and the wait's limit
		g.clk.Advance(time.Minute)
		g.clk.BlockUntil(2)
		if d := g.item(id); d.Item.Stage != pipeline.Build || d.Lease == nil || d.Lease.Note != waitEmulator || g.prs.calls() != 0 {
			t.Fatalf("while the emulator was held: %s %+v", d.Item.Stage, d.Lease)
		}
		held.Close()
		wait()
		if d := g.item(id); d.Item.Stage != pipeline.Review {
			t.Fatalf("after the emulator was freed: %s (question %q)", d.Item.Stage, d.Item.Question)
		}
	}
}

// The agent's own time cap leaves out its harness commands' emulator waits, as loopd's does
// (#145, #119): an agent whose `up` waits 3 minutes for the emulator is not ended at its
// cap (doubled by pipeline.MaxRunFor to 2 minutes), and is ended 3 minutes after it.
func TestTimeCapLeavesOutTheEmulatorWait(t *testing.T) {
	g := newRig(t, fakeclaude.HarnessHang)
	g.passThroughFence()
	g.harnessRepo("")
	g.r.Cfg.Capabilities = []string{pipeline.ResourceEmulator}
	one := 1
	g.st.SetControl(g.ctx, "user:alex", store.ControlPatch{MaxRunMinutes: &one})
	held, err := lockFile(g.r.Cfg.emulatorLock())
	if err != nil {
		t.Fatal(err)
	}
	id := g.toBuildNeeding("Run the flows", pipeline.ResourceEmulator)
	wait := g.runAsync()
	for i := 0; i < 1000 && !strings.Contains(g.logs.String(), waitEmulator); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.Contains(g.logs.String(), waitEmulator) {
		t.Fatalf("up did not wait for the emulator; log:\n%s", g.logs.String())
	}
	ended := func() bool {
		time.Sleep(200 * time.Millisecond)
		return strings.Contains(g.logs.String(), "agent ended")
	}
	g.clk.BlockUntil(2) // the heartbeat and the cap
	g.clk.Advance(3 * time.Minute)
	g.clk.BlockUntil(2)
	if ended() {
		t.Fatalf("ended while it waited for the emulator; log:\n%s", g.logs.String())
	}
	held.Close()
	waitFile(t, filepath.Join(g.r.Cfg.WorkRoot, fmt.Sprintf("%d-build", id), "wip.txt"))
	// pipeline.MaxRunFor doubles the 1-minute cap for an emulator build (#150): 2 minutes.
	g.clk.Advance(89 * time.Second) // 4 min 29 s: the 90 s left of the cap, plus the wait, not up yet
	if ended() {
		t.Fatalf("ended before the cap plus the wait; log:\n%s", g.logs.String())
	}
	g.clk.Advance(time.Second)
	wait()
	if d := g.item(id); d.Item.Stage != pipeline.NeedsYou || !strings.Contains(d.Item.Question, "time cap (2 minutes)") {
		t.Fatalf("%s %q", d.Item.Stage, d.Item.Question)
	}
}
