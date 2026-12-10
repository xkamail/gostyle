package user

import "testing"

func TestTested(t *testing.T) {
	if tested() != tested() {
		t.Fatal("tested() changed")
	}
}
