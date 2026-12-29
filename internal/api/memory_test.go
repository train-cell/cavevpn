package api

import (
	"runtime"
	"testing"
)

// A password check needs 64 MiB for a moment. A home server that keeps them for
// minutes has less for everything else.
func TestPasswordCheckGivesItsMemoryBack(t *testing.T) {
	stored, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if !VerifyPassword(stored, "correct horse battery") {
			t.Fatal("the right password was refused")
		}
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	if kept := (m.HeapSys - m.HeapReleased) >> 20; kept >= argonMemory>>10 {
		t.Fatalf("%d MiB are still held", kept)
	}
}

func BenchmarkVerifyPassword(b *testing.B) {
	stored, err := HashPassword("correct horse battery")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		VerifyPassword(stored, "correct horse battery")
	}
}
