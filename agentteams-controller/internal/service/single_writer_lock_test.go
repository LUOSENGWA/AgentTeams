package service

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAcquireGovernanceLockCreatesLockFile(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agents")
	d := NewDeployer(DeployerConfig{AgentFSDir: dir})
	release := d.acquireGovernanceLock(context.Background())
	defer release()
	if _, err := os.Stat(filepath.Join(dir, governanceLockFileName)); err != nil {
		t.Fatalf("lock file not created: %v", err)
	}
}

func TestAcquireGovernanceLockSerializesAcrossInstances(t *testing.T) {
	// Two Deployer instances sharing AgentFSDir model two controller
	// processes: their mutexes are independent, so only the flock must
	// serialize them.
	dir := filepath.Join(t.TempDir(), "agents")
	first := NewDeployer(DeployerConfig{AgentFSDir: dir})
	second := NewDeployer(DeployerConfig{AgentFSDir: dir})

	releaseFirst := first.acquireGovernanceLock(context.Background())

	acquired := make(chan func(), 1)
	go func() {
		acquired <- second.acquireGovernanceLock(context.Background())
	}()

	select {
	case <-acquired:
		t.Fatal("second instance acquired the governance lock while the first held it")
	case <-time.After(200 * time.Millisecond):
		// still blocked, as required
	}

	releaseFirst()

	select {
	case releaseSecond := <-acquired:
		releaseSecond()
	case <-time.After(5 * time.Second):
		t.Fatal("second instance did not acquire the governance lock after release")
	}
}

func TestAcquireGovernanceLockSerializesInProcessWithoutAgentFSDir(t *testing.T) {
	// Without AgentFSDir there is no file lock; the mutex alone must still
	// serialize goroutines on the same Deployer.
	d := NewDeployer(DeployerConfig{})

	release := d.acquireGovernanceLock(context.Background())

	acquired := make(chan struct{}, 1)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		rel := d.acquireGovernanceLock(context.Background())
		acquired <- struct{}{}
		rel()
	}()

	select {
	case <-acquired:
		t.Fatal("second goroutine acquired the governance lock while the first held it")
	case <-time.After(200 * time.Millisecond):
	}

	release()
	wg.Wait()
}

// TestGovernanceLockSentinelHolder is the stop-old-start-new sentinel child:
// when T58_SENTINEL_HOLD=1 it acquires the governance lock for
// T58_SENTINEL_DIR, signals readiness via a marker file, then holds the lock
// until killed. It is skipped in normal runs.
func TestGovernanceLockSentinelHolder(t *testing.T) {
	if os.Getenv("T58_SENTINEL_HOLD") != "1" {
		t.Skip("sentinel holder only runs as a re-executed child")
	}
	dir := os.Getenv("T58_SENTINEL_DIR")
	if dir == "" {
		t.Fatal("T58_SENTINEL_DIR not set")
	}
	d := NewDeployer(DeployerConfig{AgentFSDir: dir})
	release := d.acquireGovernanceLock(context.Background())
	defer release()
	if err := os.WriteFile(filepath.Join(dir, ".sentinel-ready"), []byte("held"), 0o644); err != nil {
		t.Fatalf("write ready marker: %v", err)
	}
	// Hold until the parent kills us (SIGKILL); the kernel must release the
	// flock on process death so a new writer can start.
	time.Sleep(24 * time.Hour)
}

// TestAcquireGovernanceLockStopOldStartNewSentinel proves the stop-old /
// start-new handover across real processes: while a sentinel process holds
// the flock, a new writer blocks; after the sentinel is SIGKILLed (no
// release call, no cleanup), the new writer acquires promptly — no stale
// lock, unlike a lock-file/heartbeat design.
func TestAcquireGovernanceLockStopOldStartNewSentinel(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agents")
	ready := filepath.Join(dir, ".sentinel-ready")

	cmd := exec.Command(os.Args[0], "-test.run", "^TestGovernanceLockSentinelHolder$", "-test.v")
	cmd.Env = append(os.Environ(),
		"T58_SENTINEL_HOLD=1",
		"T58_SENTINEL_DIR="+dir,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sentinel holder: %v", err)
	}
	// Best-effort cleanup if the test fails before killing the holder.
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sentinel holder did not signal readiness")
		}
		time.Sleep(20 * time.Millisecond)
	}

	d := NewDeployer(DeployerConfig{AgentFSDir: dir})
	acquired := make(chan func(), 1)
	go func() {
		acquired <- d.acquireGovernanceLock(context.Background())
	}()

	select {
	case <-acquired:
		t.Fatal("new writer acquired the governance lock while the sentinel held it")
	case <-time.After(300 * time.Millisecond):
		// blocked, as required
	}

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill sentinel holder: %v", err)
	}
	_ = cmd.Wait()

	select {
	case release := <-acquired:
		release()
	case <-time.After(5 * time.Second):
		t.Fatal("new writer did not acquire the governance lock after the sentinel was killed (stale lock)")
	}
}

func TestAcquireGovernanceLockReusableAfterRelease(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agents")
	d := NewDeployer(DeployerConfig{AgentFSDir: dir})
	for i := 0; i < 3; i++ {
		done := make(chan struct{})
		go func() {
			defer close(done)
			release := d.acquireGovernanceLock(context.Background())
			release()
		}()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: acquire/release did not complete", i)
		}
	}
}
