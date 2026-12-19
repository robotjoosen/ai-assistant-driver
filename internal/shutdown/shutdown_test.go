package shutdown

import (
	"testing"
	"time"
)

func TestManager_DoneClosesAfterAddedFuncsRan(t *testing.T) {
	m := New()

	ran, doneBeforeRun := false, false
	m.Add(func() {
		ran = true
		select {
		case <-m.Done():
			doneBeforeRun = true
		default:
		}
	})

	m.Cancel()

	select {
	case <-m.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done was not closed")
	}

	if !ran {
		t.Error("a func added with Add had not run when Done closed")
	}
	if doneBeforeRun {
		t.Error("Done was closed before a func added with Add ran")
	}
}
