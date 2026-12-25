package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The running test finds zones through GOROOT, so only the link list shows what the installed program has.
func TestMemorydCarriesTheTimeZoneDatabase(t *testing.T) {
	out, err := exec.Command("go", "list", "-deps", ".").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(strings.Fields(string(out)), "time/tzdata") {
		t.Fatal("memoryd would refuse every named time zone on Windows")
	}
}
