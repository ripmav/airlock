package main

import (
	"slices"
	"testing"

	"github.com/alecthomas/kong"
)

func TestRunArgsReachClaude(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in   []string
		want []string
	}{
		{[]string{"run", "--", "-p", "hi"}, []string{"-p", "hi"}},
		{[]string{"run", "--keep", "--", "--resume"}, []string{"--resume"}},
		{[]string{"run"}, nil},
	} {
		var c CLI
		p, err := kong.New(&c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Parse(tc.in); err != nil {
			t.Fatalf("Parse(%q): %v", tc.in, err)
		}
		if !slices.Equal(c.Run.Args, tc.want) {
			t.Errorf("Parse(%q) args = %q, want %q", tc.in, c.Run.Args, tc.want)
		}
	}
}
