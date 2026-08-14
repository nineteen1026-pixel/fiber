package fiber

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Test_App_Init_ReleasesMutexOnPanic reproduces a deadlock that occurred when
// app.init() panicked while the application mutex was held.
//
// initServices panics if a configured service fails to start, and that panic
// happened while app.mutex was locked (the unlock was a plain statement further
// down init(), skipped on panic). Because sync.Mutex is not reentrant, any
// later call that needs the mutex — such as ShutdownWithContext — would block
// forever.
//
// With the fix, the lock is released via defer even on the panic path, so a
// subsequent Shutdown returns promptly instead of deadlocking.
func Test_App_Init_ReleasesMutexOnPanic(t *testing.T) {
	t.Parallel()

	// A service whose Start returns an error causes initServices to panic,
	// which propagates out of init() while the mutex is held.
	failingService := &mockService{
		name:       "failing-service",
		startError: errors.New("boom"),
	}

	// Build the App directly (mirroring the existing Test_InitServices setup)
	// so the app pointer survives the panic that init() raises.
	app := &App{
		config:     Config{Services: []Service{failingService}},
		configured: Config{Services: []Service{failingService}},
		state:      newState(),
	}
	app.hooks = newHooks(app)

	// init() panics during initServices; recover so we can probe the lock.
	require.Panics(t, func() { app.init() })

	// server is created after initServices in init(), so it stays nil on panic.
	// ShutdownWithContext acquires the mutex and then returns ErrNotRunning. If
	// the mutex was left locked by the panic, this call hangs.
	done := make(chan error, 1)
	go func() {
		done <- app.Shutdown()
	}()

	select {
	case err := <-done:
		// The mutex was released: Shutdown ran and hit the not-running path.
		require.ErrorIs(t, err, ErrNotRunning)
	case <-time.After(3 * time.Second):
		t.Fatal("app.Shutdown deadlocked: init() left the mutex locked after a panic")
	}

	// TryLock must succeed, proving the mutex is fully free.
	require.True(t, app.mutex.TryLock(), "mutex should be free after init() panicked")
	app.mutex.Unlock()

	// A second, well-behaved init on a fresh app still works (regression guard).
	okApp := New(Config{Services: []Service{&mockService{name: "dep1"}}})
	require.NoError(t, okApp.Shutdown())
}
