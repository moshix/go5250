// This file is part of https://github.com/moshix/go5250/

package go5250

import (
	"regexp"
	"testing"
)

// The version must stay a plain MAJOR.MINOR.PATCH so it can be compared
// with the git tag (vMAJOR.MINOR.PATCH) a release is published under.
func TestVersionFormat(t *testing.T) {
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(Version) {
		t.Fatalf("Version %q is not MAJOR.MINOR.PATCH", Version)
	}
	if Version != "0.2.0" {
		t.Fatalf("Version is %q, want 0.2.0", Version)
	}
}
