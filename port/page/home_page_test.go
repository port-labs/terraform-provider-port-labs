package page

import "testing"

func TestIsHomePageIdentifier(t *testing.T) {
	t.Parallel()

	if !isHomePageIdentifier("$home") {
		t.Fatal("expected $home to be recognized as the home page identifier")
	}
	if isHomePageIdentifier("home") || isHomePageIdentifier("$Home") {
		t.Fatal("home page identifier matching must be exact")
	}
}