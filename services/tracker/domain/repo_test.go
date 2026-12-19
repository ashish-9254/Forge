package domain

import "testing"

func TestSameRepoIgnoresCaseAndSpaces(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"IMG/chakra", "img/Chakra", true},
		{" IMG/chakra ", "IMG/chakra", true},
		{"IMG/chakra", "IMG/other", false},
		{"IMG/chakra", "", false},
		{"", "", false},
	}
	for _, c := range cases {
		if got := SameRepo(c.a, c.b); got != c.want {
			t.Errorf("SameRepo(%q, %q): expected %v, got %v", c.a, c.b, c.want, got)
		}
	}
}
