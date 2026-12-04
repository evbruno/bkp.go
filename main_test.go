package main

import (
	"strings"
	"testing"

	"github.com/evbruno/bkp.go/internal/config"
)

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

func TestFindService(t *testing.T) {
	projects := []config.Project{{Name: "alpha"}, {Name: "beta"}}
	got, err := findService(projects, "beta")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "beta" {
		t.Fatalf("selected service = %q, want beta", got.Name)
	}
	if _, err := findService(projects, "missing"); err == nil {
		t.Fatal("findService accepted an unknown service")
	}
}

func TestChooseServices(t *testing.T) {
	projects := []config.Project{{Name: "alpha"}, {Name: "beta"}, {Name: "gamma"}, {Name: "delta"}}
	var output strings.Builder
	got, err := chooseServices(projects, strings.NewReader("b\ns\nBKP\nskip\n"), &output)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "alpha" || got[1].Name != "gamma" {
		t.Fatalf("selected services = %+v, want alpha and gamma", got)
	}
	if !strings.Contains(output.String(), "Backup beta? [b]kp/[s]kip: ") {
		t.Errorf("prompt output missing beta: %q", output.String())
	}
}

func TestChooseServicesRejectsInvalidAndMissingAnswers(t *testing.T) {
	projects := []config.Project{{Name: "alpha"}}
	var output strings.Builder
	got, err := chooseServices(projects, strings.NewReader("no\nskip\n"), &output)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Fatalf("selected services = %+v, want none", got)
	}
	if !strings.Contains(output.String(), "Please enter bkp (b) or skip (s).") {
		t.Errorf("invalid answer was not explained: %q", output.String())
	}

	if _, err := chooseServices(projects, strings.NewReader(""), &output); err == nil {
		t.Fatal("chooseServices accepted missing input")
	}
}

