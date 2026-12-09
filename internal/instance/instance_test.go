package instance

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestSecondAcquireFails holds the lock in a child process: flock is per
// open file description, and a second open in the same process would succeed
// and prove nothing about the case that matters, two processes.
func TestSecondAcquireFails(t *testing.T) {
	if os.Getenv("INSTANCE_TEST_HOLD") == "1" {
		lock, err := Acquire(os.Getenv("INSTANCE_TEST_PATH"))
		if err != nil {
			t.Fatalf("child acquire: %v", err)
		}
		defer lock.Release()
		time.Sleep(30 * time.Second)
		return
	}

	path := filepath.Join(t.TempDir(), "instance.lock")
	cmd := exec.Command(os.Args[0], "-test.run=TestSecondAcquireFails")
	cmd.Env = append(os.Environ(),
		"INSTANCE_TEST_HOLD=1",
		"INSTANCE_TEST_PATH="+path,
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start the holder: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	// The holder writes its pid once it has the lock.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			lock, err := Acquire(path)
			if err != nil {
				var running *ErrAlreadyRunning
				if !errors.As(err, &running) {
					t.Fatalf("want ErrAlreadyRunning, got %T: %v", err, err)
				}
				if running.PID == 0 {
					t.Error("the error should name the holding pid")
				}
				return
			}
			lock.Release()
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("never observed the child's lock")
}

func TestReleaseLetsAnotherTakeIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "instance.lock")
	first, err := Acquire(path)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	first.Release()
	second, err := Acquire(path)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	second.Release()
}
