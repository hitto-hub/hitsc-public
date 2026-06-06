package snapshot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWaitForLogMarker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stderr.log")
	done := make(chan error, 1)
	go func() {
		done <- waitForLogMarker(context.Background(), path, ReuniqueWaitingMarker, 2*time.Second)
	}()

	time.Sleep(50 * time.Millisecond)
	if err := os.WriteFile(path, []byte("booting\n"+ReuniqueWaitingMarker+"\n"), 0644); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("waitForLogMarker() error = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("waitForLogMarker() did not return")
	}
}

func TestWaitForLogMarkerTimeout(t *testing.T) {
	err := waitForLogMarker(context.Background(), filepath.Join(t.TempDir(), "missing.log"), ReuniqueWaitingMarker, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "timed out waiting for marker") {
		t.Fatalf("waitForLogMarker() error = %v, want timeout", err)
	}
}

func TestWaitForLogMarkerAnyAcceptsStdout(t *testing.T) {
	dir := t.TempDir()
	stdout := filepath.Join(dir, "stdout.log")
	stderr := filepath.Join(dir, "stderr.log")
	if err := os.WriteFile(stdout, []byte(ReuniqueWaitingMarker+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := waitForLogMarkerAny(context.Background(), []string{stdout, stderr}, ReuniqueWaitingMarker, time.Second); err != nil {
		t.Fatalf("waitForLogMarkerAny() error = %v", err)
	}
}

func TestValidateReadyPoint(t *testing.T) {
	for _, readyPoint := range []string{ReadyPointSSH, ReadyPointReuniqueWaiting} {
		if err := validateReadyPoint(readyPoint); err != nil {
			t.Fatalf("validateReadyPoint(%q) error = %v", readyPoint, err)
		}
	}
	if err := validateReadyPoint("problem_ready"); err == nil {
		t.Fatal("validateReadyPoint() accepted unsupported ready point")
	}
}

func TestNormalizePrepareProfileDefaultsToFast(t *testing.T) {
	opts := PrepareOptions{}
	if err := normalizePrepareProfile(&opts); err != nil {
		t.Fatal(err)
	}
	if opts.Profile != ProfileFast {
		t.Fatalf("Profile = %q, want %q", opts.Profile, ProfileFast)
	}
	if opts.ReadyPoint != ReadyPointSSH {
		t.Fatalf("ReadyPoint = %q, want %q", opts.ReadyPoint, ReadyPointSSH)
	}
}

func TestNormalizePrepareProfileReunique(t *testing.T) {
	opts := PrepareOptions{Profile: ProfileReunique}
	if err := normalizePrepareProfile(&opts); err != nil {
		t.Fatal(err)
	}
	if opts.ReadyPoint != ReadyPointReuniqueWaiting {
		t.Fatalf("ReadyPoint = %q, want %q", opts.ReadyPoint, ReadyPointReuniqueWaiting)
	}
}

func TestNormalizePrepareProfileInfersFromReadyPoint(t *testing.T) {
	opts := PrepareOptions{ReadyPoint: ReadyPointReuniqueWaiting, ReadyPointSet: true}
	if err := normalizePrepareProfile(&opts); err != nil {
		t.Fatal(err)
	}
	if opts.Profile != ProfileReunique {
		t.Fatalf("Profile = %q, want %q", opts.Profile, ProfileReunique)
	}
}

func TestNormalizePrepareProfileRejectsMismatch(t *testing.T) {
	opts := PrepareOptions{Profile: ProfileFast, ReadyPoint: ReadyPointReuniqueWaiting, ReadyPointSet: true}
	if err := normalizePrepareProfile(&opts); err == nil {
		t.Fatal("normalizePrepareProfile() accepted mismatched profile and ready point")
	}
}

func TestNormalizePrepareProfileRejectsStrictForNow(t *testing.T) {
	opts := PrepareOptions{Profile: ProfileStrict}
	if err := normalizePrepareProfile(&opts); err == nil {
		t.Fatal("normalizePrepareProfile() accepted snapshot-strict")
	}
}
