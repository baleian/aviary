package sandboxtest

import "testing"

func TestServiceKeepsTheContract(t *testing.T) {
	s := New(t)
	Contract(t, s, s.Slow)
}
