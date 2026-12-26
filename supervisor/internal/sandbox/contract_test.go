package sandbox_test

import (
	"testing"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/sandboxtest"
)

func TestClientKeepsTheContract(t *testing.T) {
	client, slow := sandbox.Served(t)
	sandboxtest.Contract(t, client, slow)
}
