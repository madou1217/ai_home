package clilaunch

import "testing"

func TestIsInteractiveDistinguishesTUIFromSubcommands(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want bool
	}{
		{name: "tui", args: []string{"--standalone", "--auto"}, want: true},
		{name: "tui with session flag", args: []string{"--standalone", "--session", "ses_1"}, want: true},
		{name: "run subcommand", args: []string{"run", "--standalone", "hello"}, want: false},
		{name: "models subcommand", args: []string{"models"}, want: false},
	}
	for _, testCase := range cases {
		if got := IsInteractive(testCase.args); got != testCase.want {
			t.Errorf("%s: IsInteractive(%v) = %v, want %v", testCase.name, testCase.args, got, testCase.want)
		}
	}
}
