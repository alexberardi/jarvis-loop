package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/alexberardi/jarvis-loop/internal/pipeline"
)

// The emulator lock (#145, docs/decisions/2026-12-24-emulator-lock-per-command.md): a runner has
// one emulator, and an emulator item holds it only while a harness command or a verify step
// runs, not for its whole run, so several emulator items run at once on one runner.

// waitEmulator is the running note (and activity step) of a run waiting for the emulator.
const waitEmulator = "waiting for the emulator"

// emulatorLock is the runner's emulator lock file: beside its verify lock, so a sandbox's runner
// has its own.
func (c *Config) emulatorLock() string {
	return filepath.Join(filepath.Dir(c.VerifyLock), "emulator.lock")
}

// needsEmulator says whether ru's item (or regression suite) needs the emulator.
func (ru *run) needsEmulator() bool {
	return slices.Contains(ru.item.Resources, pipeline.ResourceEmulator)
}

func (ru *run) waitingForEmulator() bool { return atomic.LoadInt32(&ru.emuWaiting) > 0 }

// agentNote is the running note of ru's agent heartbeat.
func (ru *run) agentNote(toolCalls int) string {
	if ru.waitingForEmulator() {
		return waitEmulator
	}
	return fmt.Sprintf("agent running: %d tool calls", toolCalls)
}

var errEmulatorWithdrawn = errors.New("the command was withdrawn while it waited for the emulator")

// holdEmulator takes the emulator lock for one harness command of ru (a no-op when its item needs
// no emulator), waiting while another run's command holds it; gone (the client withdrew, or the
// session ended) gives up. The agent's heartbeat goes on meanwhile and carries the wait, which
// loopd adds to the run's cap like the verify lock's (#119).
func (r *Runner) holdEmulator(ru *run, gone <-chan struct{}) (func(), error) {
	if !ru.needsEmulator() {
		return func() {}, nil
	}
	path := r.cfgOf(ru).emulatorLock()
	if f, err := tryLockFile(path); err != nil {
		return nil, fmt.Errorf("the emulator lock %s: %w", path, err)
	} else if f != nil {
		return func() { closeLock(f) }, nil
	}
	r.Log.Info(waitEmulator, "item", ru.item.ID, "lock", path)
	atomic.AddInt32(&ru.emuWaiting, 1)
	defer atomic.AddInt32(&ru.emuWaiting, -1)
	defer r.lockWaiting(ru)()
	var f *os.File
	var lerr error
	got := make(chan struct{})
	go func() {
		f, lerr = lockFile(path)
		close(got)
	}()
	select {
	case <-got:
	case <-gone:
		go func() { <-got; closeLock(f) }()
		return nil, errEmulatorWithdrawn
	}
	if lerr != nil {
		return nil, fmt.Errorf("the emulator lock %s: %w", path, lerr)
	}
	return func() { closeLock(f) }, nil
}

// acquireEmulatorLock is holdEmulator for the runner's own steps (verify, a regression run):
// heartbeating with the note while it waits, up to VerifyLockWait. They take it after the verify
// lock; a harness command takes only this one, so the order has no cycle.
func (r *Runner) acquireEmulatorLock(ctx context.Context, ru *run, need bool) (func(), error) {
	if !need {
		return func() {}, nil
	}
	return r.acquireLock(ctx, ru, r.cfgOf(ru).emulatorLock(), waitEmulator, "another run")
}
