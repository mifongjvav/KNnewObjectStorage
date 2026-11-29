package systemdirs

import "testing"

func TestDownloads(t *testing.T) {
	p := Downloads()
	if p == "" || p == "." {
		t.Fatalf("Downloads() = %q", p)
	}
	t.Logf("Downloads() = %s", p)
}
