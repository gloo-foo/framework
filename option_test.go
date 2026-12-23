package gloo_test

import (
	"strings"
	"testing"

	gloo "github.com/gloo-foo/framework"
)

// settings are the settings of a command under test. trace records the order in
// which the options were applied.
type settings struct {
	trace string
	lines int
}

// lines replaces a setting, and mark adds to one.
type (
	lines int
	mark  string
)

func (n lines) Configure(s settings) settings { s.lines = int(n); return s }

func (m mark) Configure(s settings) settings { s.trace += string(m); return s }

// other is an option of another command.
type other struct{}

func (other) Configure(s string) string { return s }

// TestOption pins O1. The compiler applies the same rule to an argument as this
// type assertion applies to a value.
func TestOption(t *testing.T) {
	t.Parallel()

	tests := []struct {
		value any
		name  string
		want  bool
	}{
		{name: "O1/own_option", value: lines(5), want: true},
		{name: "O1/file_operand", value: gloo.File("a.txt"), want: false},
		{name: "O1/string", value: "a.txt", want: false},
		{name: "O1/number", value: 5, want: false},
		{name: "O1/option_of_another_command", value: other{}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if _, got := tt.value.(gloo.Option[settings]); got != tt.want {
				t.Errorf("%T is an option of the command: got %t, want %t", tt.value, got, tt.want)
			}
		})
	}
}

func TestConfigure(t *testing.T) {
	t.Parallel()

	defaults := settings{trace: "d", lines: 10}
	tests := []struct {
		name    string
		options []gloo.Option[settings]
		want    settings
	}{
		{name: "O2/one_option", options: []gloo.Option[settings]{lines(5)}, want: settings{trace: "d", lines: 5}},
		{
			name:    "O2/zero_value_replaces_a_default",
			options: []gloo.Option[settings]{lines(0)},
			want:    settings{trace: "d", lines: 0},
		},
		{
			name:    "O2/later_replaces_earlier",
			options: []gloo.Option[settings]{lines(5), lines(7)},
			want:    settings{trace: "d", lines: 7},
		},
		{
			name:    "O2/order_given",
			options: []gloo.Option[settings]{mark("a"), lines(5), mark("b")},
			want:    settings{trace: "dab", lines: 5},
		},
		{name: "O3/no_options", options: nil, want: defaults},
		{name: "O4/only_nil", options: []gloo.Option[settings]{nil}, want: defaults},
		{
			name:    "O4/nil_between_options",
			options: []gloo.Option[settings]{mark("a"), nil, mark("b")},
			want:    settings{trace: "dab", lines: 10},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := gloo.Configure(defaults, tt.options...); got != tt.want {
				t.Errorf("Configure() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// FuzzConfigureOrder checks O2 against its definition for any list of options:
// options that each add one mark add the marks in the order given.
func FuzzConfigureOrder(f *testing.F) {
	for _, seed := range []string{"", "a", "ab", "ba", "aab", "é\x00z"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, marks string) {
		each := strings.Split(marks, "")
		options := make([]gloo.Option[settings], 0, len(each))
		for _, m := range each {
			options = append(options, mark(m))
		}

		if got := gloo.Configure(settings{}, options...).trace; got != marks {
			t.Errorf("Configure applied %q, want %q", got, marks)
		}
	})
}
