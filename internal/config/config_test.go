package config

import "testing"

func TestDefaultFirecrackerBinFindsLocalInstall(t *testing.T) {
	got := defaultFirecrackerBin()
	if got == "" {
		t.Fatal("defaultFirecrackerBin returned empty path")
	}
}
