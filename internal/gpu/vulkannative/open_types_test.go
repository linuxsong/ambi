package vulkannative

import "testing"

func TestNormalizeOpenOptions(t *testing.T) {
	cases := []struct {
		name       string
		env        string
		opts       OpenOptions
		wantFilter string
		wantFlight int
	}{
		{
			name:       "defaults",
			wantFilter: "auto",
			wantFlight: 1,
		},
		{
			name:       "env_override",
			env:        "  lavapipe  ",
			wantFilter: "lavapipe",
			wantFlight: 1,
		},
		{
			name:       "env_auto_case_insensitive",
			env:        "AUTO",
			wantFilter: "auto",
			wantFlight: 1,
		},
		{
			name:       "explicit_override_beats_env",
			env:        "software",
			opts:       OpenOptions{AdapterOverride: "hardware", MaxInFlight: 3},
			wantFilter: "hardware",
			wantFlight: 3,
		},
		{
			name:       "max_in_flight_clamps_high",
			opts:       OpenOptions{MaxInFlight: 99},
			wantFilter: "auto",
			wantFlight: 4,
		},
		{
			name:       "max_in_flight_clamps_low",
			opts:       OpenOptions{MaxInFlight: -2},
			wantFilter: "auto",
			wantFlight: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(AdapterEnv, tc.env)
			gotFilter, gotFlight := normalizeOpenOptions(tc.opts)
			if gotFilter != tc.wantFilter || gotFlight != tc.wantFlight {
				t.Fatalf("normalizeOpenOptions(%+v) = (%q, %d), want (%q, %d)",
					tc.opts, gotFilter, gotFlight, tc.wantFilter, tc.wantFlight)
			}
		})
	}
}
