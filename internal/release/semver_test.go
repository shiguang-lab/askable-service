package release

import "testing"

func TestCompare(t *testing.T) {
	if Compare("1.0.0", "1.0.1") >= 0 {
		t.Fatal("1.0.0 should be older")
	}
	if Compare("v1.2.0", "1.2.0") != 0 {
		t.Fatal("v prefix should be ignored")
	}
	if Compare("1.2.0", "1.2.0-beta.1") <= 0 {
		t.Fatal("stable should beat prerelease")
	}
}
