package worker

import (
	"path/filepath"
	"testing"
)

func TestReadinessTracksLiveListener(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ready.sock")
	if probeReadiness(path) == nil {
		t.Fatal("probe passed before startup")
	}
	closeReady, err := serveReadiness(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(closeReady)
	for range 2 {
		if err := probeReadiness(path); err != nil {
			t.Fatal(err)
		}
	}
	closeReady()
	if probeReadiness(path) == nil {
		t.Fatal("probe passed after shutdown")
	}
}
