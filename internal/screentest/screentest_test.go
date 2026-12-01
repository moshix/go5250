package screentest

import (
	"fmt"
	"testing"

	"github.com/moshix/go5250"
)

// recorder counts the errors Check reports instead of failing.
type recorder struct {
	testing.TB
	errs []string
}

func (r *recorder) Errorf(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}
func (r *recorder) Helper() {}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name   string
		screen go5250.Screen
		values map[string]string
		bad    bool
	}{
		{"fits", go5250.Screen{{Row: 0, Col: 0, Content: Long(78)}}, nil,
			false},
		{"text in 79", go5250.Screen{{Row: 0, Col: 1, Content: Long(78)}},
			nil, true},
		{"value too long", go5250.Screen{{Row: 0, Col: 0, Name: "x"}},
			map[string]string{"x": Long(79)}, true},
		{"attribute in 79", go5250.Screen{{Row: 0, Col: 79}}, nil, true},
		{"input fits", go5250.Screen{{Row: 0, Col: 60, Write: true,
			Length: 17}}, nil, false},
		{"input end attribute in 79", go5250.Screen{{Row: 0, Col: 60,
			Write: true, Length: 18}}, nil, true},
		{"input to next field", go5250.Screen{
			{Row: 0, Col: 60, Write: true},
			{Row: 0, Col: 70, Content: "x"}}, nil, false},
		{"input without end", go5250.Screen{{Row: 0, Col: 60,
			Write: true}}, nil, true},
		// A Bypass field is an input field too, Write or not: its length
		// counts, not its content, and the terminal ends it.
		{"bypass fits", go5250.Screen{{Row: 0, Col: 60, Bypass: true,
			Length: 17, Content: Long(17)}}, nil, false},
		{"bypass end attribute in 79", go5250.Screen{{Row: 0, Col: 60,
			Bypass: true, Length: 18}}, nil, true},
		{"overlap", go5250.Screen{{Row: 0, Col: 0, Content: "abcdef"},
			{Row: 0, Col: 3, Content: "x"}}, nil, true},
		{"colour fits", go5250.Screen{{Row: 0, Col: 0, Color: go5250.Red,
			Content: Long(77)}}, nil, false},
		{"colour end attribute in 79", go5250.Screen{{Row: 0, Col: 0,
			Color: go5250.Red, Content: Long(78)}}, nil, true},
		{"off screen", go5250.Screen{{Row: 24, Col: 0, Content: "x"}}, nil,
			true},
		{"position only", go5250.Screen{{Row: 0, Col: 70,
			PositionOnly: true, Content: Long(9)}}, nil, false},
	} {
		r := &recorder{TB: t}
		Check(r, tc.name, tc.screen, tc.values, 24, 80)
		if bad := len(r.errs) > 0; bad != tc.bad {
			t.Errorf("%s: got errors %q, want bad=%v", tc.name, r.errs,
				tc.bad)
		}
	}
	// Wide screens may use the last column.
	r := &recorder{TB: t}
	Check(r, "wide", go5250.Screen{{Row: 26, Col: 1, Content: Long(130)}},
		nil, 27, 132)
	if len(r.errs) > 0 {
		t.Errorf("wide: %q", r.errs)
	}
}
