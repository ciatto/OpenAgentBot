package main

import "testing"

func TestTrainingHoldoutLossParser(t *testing.T) {
	for _, c := range []struct {
		input string
		loss  int64
		ok    bool
	}{
		{"Loading model\nTest loss 2.123, Test ppl 8.356.\n", 2123, true},
		{"Test loss 0.001, Test ppl 1.001.", 1, true},
		{"Test loss nan, Test ppl nan.", 0, false},
		{"Test loss 2.123, Test ppl 8.356.\nTest loss 1.000, Test ppl 2.718.", 0, false},
		{"Test loss 999999999999999999999.000, Test ppl inf.", 0, false},
	} {
		n, err := parseMLXTestLoss([]byte(c.input))
		if (err == nil) != c.ok || c.ok && n != c.loss {
			t.Fatalf("input %q: %d %v", c.input, n, err)
		}
	}
}
