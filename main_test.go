package main

import "testing"

func TestStatusProjectName(t *testing.T) {
	configured := map[string]struct{}{"active": {}}
	tests := []struct {
		name string
		want string
	}{
		{name: "active", want: "active"},
		{name: "removed", want: "removed [disabled]"},
		{name: "orchestrator", want: "orchestrator"},
	}
	for _, tc := range tests {
		if got := statusProjectName(tc.name, configured); got != tc.want {
			t.Errorf("statusProjectName(%q) = %q, want %q", tc.name, got, tc.want)
		}
	}
}
