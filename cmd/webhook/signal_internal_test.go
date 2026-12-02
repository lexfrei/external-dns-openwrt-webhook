//go:build unix

package main

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const signalHelperEnv = "TEST_SIGNAL_CONTEXT_HELPER"

// A shutdown can wait for the webhook write timeout, so an operator who
// stops the process by hand must be able to cut that wait short with a
// second signal.
func TestSignalContext_SecondSignalTerminates(t *testing.T) {
	t.Parallel()

	if os.Getenv(signalHelperEnv) != "" {
		signalHelper()

		return
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	//nolint:gosec // re-executes this test binary
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestSignalContext_SecondSignalTerminates$")

	cmd.Env = append(os.Environ(), signalHelperEnv+"=1")

	output, err := cmd.CombinedOutput()

	var exitErr *exec.ExitError

	require.ErrorAs(t, err, &exitErr, string(output))

	status, ok := exitErr.Sys().(syscall.WaitStatus)
	require.True(t, ok)
	assert.True(t, status.Signaled(), "the helper outlived the second signal: %s", output)
	assert.Equal(t, syscall.SIGTERM, status.Signal())
	assert.Contains(t, string(output), "first signal handled")
}

func signalHelper() {
	ctx := signalContext()

	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)

	<-ctx.Done()

	_, _ = os.Stdout.WriteString("first signal handled\n")

	for range 100 {
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)

		time.Sleep(50 * time.Millisecond)
	}

	os.Exit(0)
}
