package platform

import "testing"

func TestHourCycleFromPattern(t *testing.T) {
	for _, test := range []struct {
		pattern string
		want    uint8
	}{
		{"", 0},
		{"H:mm", 24},
		{"k:mm", 24},
		{"h:mm:ss tt", 12},
		{"a K:mm", 12},
		{"'HH' h 'o''clock'", 12},
		{"'hh' HH:mm:ss", 24},
		{"'k' 'K'", 0},
	} {
		if got := HourCycleFromPattern(test.pattern); got != test.want {
			t.Errorf("HourCycleFromPattern(%q) = %d, want %d", test.pattern, got, test.want)
		}
	}
}

func TestParseWindowsGrouping(t *testing.T) {
	for _, test := range []struct {
		in   string
		want NumberGrouping
	}{
		{"", NumberGrouping{}},
		{" ", NumberGrouping{}},
		{"0", NumberGrouping{Kind: NumberGroupingDisabled}},
		{"3;0", NumberGrouping{Kind: NumberGroupingPattern, Sizes: [8]uint8{3}, Count: 1, RepeatLast: true}},
		{"3;2;0", NumberGrouping{Kind: NumberGroupingPattern, Sizes: [8]uint8{3, 2}, Count: 2, RepeatLast: true}},
		{"3;2", NumberGrouping{Kind: NumberGroupingPattern, Sizes: [8]uint8{3, 2}, Count: 2, RepeatLast: false}},
		{"3", NumberGrouping{Kind: NumberGroupingPattern, Sizes: [8]uint8{3}, Count: 1, RepeatLast: false}},
		{"3;2;1;2;3;2;1;2", NumberGrouping{Kind: NumberGroupingPattern, Sizes: [8]uint8{3, 2, 1, 2, 3, 2, 1, 2}, Count: 8, RepeatLast: false}},
		{"3;2;1;2;3;2;1;2;0", NumberGrouping{Kind: NumberGroupingPattern, Sizes: [8]uint8{3, 2, 1, 2, 3, 2, 1, 2}, Count: 8, RepeatLast: true}},
		{"3;2;1;2;3;2;1;2;3", NumberGrouping{}}, // cap+1 exceeds 8 sizes
		{"3;0;2", NumberGrouping{}},
		{"0;0", NumberGrouping{}},
		{"3;", NumberGrouping{}},
		{"10;0", NumberGrouping{}},
		{"a;0", NumberGrouping{}},
	} {
		if got := ParseWindowsGrouping(test.in); got != test.want {
			t.Errorf("ParseWindowsGrouping(%q) = %+v, want %+v", test.in, got, test.want)
		}
	}
}
