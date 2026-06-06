package model

import "testing"

func TestValidateDriveID(t *testing.T) {
	for _, id := range []string{"identity", "data-1", "DATA_2"} {
		if err := ValidateDriveID(id); err != nil {
			t.Fatalf("ValidateDriveID(%q) error = %v", id, err)
		}
	}
	for _, id := range []string{"", "../x", "data/1", "data.1"} {
		if err := ValidateDriveID(id); err == nil {
			t.Fatalf("ValidateDriveID(%q) error = nil, want error", id)
		}
	}
}
