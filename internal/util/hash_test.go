package util

import "testing"

func TestHashEqual(t *testing.T) {
	tests := []struct {
		name     string
		expected string
		actual   string
		want     bool
	}{
		{"equal", "abc123", "abc123", true},
		{"different", "abc123", "abc124", false},
		{"different length", "abc123", "abc12", false},
		{"actual is longer", "abc", "abc123", false},
		{"both empty", "", "", true},
		{"expected empty", "", "abc", false},
		{"actual empty", "abc", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := HashEqual(tt.expected, tt.actual); got != tt.want {
				t.Fatalf("HashEqual(%q, %q) = %v, want %v", tt.expected, tt.actual, got, tt.want)
			}
		})
	}
}
