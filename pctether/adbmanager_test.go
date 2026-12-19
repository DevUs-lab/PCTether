package main

import (
	"reflect"
	"testing"
)

func TestMissingForwards(t *testing.T) {
	full := "SERIAL1 tcp:1080 tcp:1080\nSERIAL1 tcp:1081 tcp:1081\nSERIAL1 tcp:1082 tcp:1082\n"
	if got := missingForwards(full, "SERIAL1"); len(got) != 0 {
		t.Fatalf("expected no missing forwards, got %v", got)
	}

	// A serial change or stale entry must not count as our forwards.
	other := "OTHER tcp:1080 tcp:1080\nSERIAL1 tcp:1080 tcp:1081\n"
	want := []string{"tcp:1080", "tcp:1081", "tcp:1082"}
	if got := missingForwards(other, "SERIAL1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("missingForwards = %v, want %v", got, want)
	}

	partial := "SERIAL1 tcp:1080 tcp:1080\nSERIAL1 tcp:1081 tcp:1081\n"
	want = []string{"tcp:1082"}
	if got := missingForwards(partial, "SERIAL1"); !reflect.DeepEqual(got, want) {
		t.Fatalf("missingForwards = %v, want %v", got, want)
	}
}
