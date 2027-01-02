package store

import "testing"

func TestStopIsOnlyHowARunFailed(t *testing.T) {
	stopped := Run{StopRequested: true, StoppedBy: "dana@example.com", Phase: "FAILED"}
	if got := stopped.Stop(); got == nil || got.By != "dana@example.com" {
		t.Fatalf("stopped run = %+v", got)
	}
	finished := stopped
	finished.Phase = "SUCCEEDED"
	if got := finished.Stop(); got != nil {
		t.Fatalf("a run that finished before the stop landed = %+v", got)
	}
	rejected := stopped
	rejected.Decisions = []byte(`[{"kind":"` + RunRejected + `","by":"sam@example.com"}]`)
	if got := rejected.Stop(); got != nil {
		t.Fatalf("a rejected run reads as stopped = %+v", got)
	}
}
