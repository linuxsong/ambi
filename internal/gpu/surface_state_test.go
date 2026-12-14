package gpu

import (
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestSurfaceRecoveryStates(t *testing.T) {
	type step struct {
		status webgpu.SurfaceStatus
		want   surfaceAction
		err    bool
	}
	cases := []struct {
		name  string
		steps []step
	}{
		{"optimal", []step{{1, actionPresent, false}, {1, actionPresent, false}}},
		{"suboptimal reconfigures once per episode", []step{
			{2, actionPresentReconfigure, false},
			{2, actionPresent, false},
			{2, actionPresent, false},
			{1, actionPresent, false}, // optimal ends the episode
			{2, actionPresentReconfigure, false},
		}},
		{"timeout and occluded skip without counting", []step{
			{3, actionSkip, false}, {0x30001, actionSkip, false},
			{3, actionSkip, false}, {0x30001, actionSkip, false},
			{3, actionSkip, false}, {1, actionPresent, false},
		}},
		{"outdated reconfigures, lost recreates", []step{
			{4, actionReconfigure, false}, {1, actionPresent, false},
			{5, actionRecreate, false}, {1, actionPresent, false},
		}},
		{"more than three consecutive failures is an error", []step{
			{4, actionReconfigure, false},
			{5, actionRecreate, false},
			{3, actionSkip, false}, // timeouts neither count nor reset
			{4, actionReconfigure, false},
			{4, actionSkip, true},
			{5, actionSkip, true},
		}},
		{"success resets the failure budget", []step{
			{4, actionReconfigure, false}, {4, actionReconfigure, false}, {4, actionReconfigure, false},
			{2, actionPresentReconfigure, false},
			{4, actionReconfigure, false}, {4, actionReconfigure, false}, {4, actionReconfigure, false},
			{4, actionSkip, true},
		}},
		{"hard recovery starts a new suboptimal episode", []step{
			{2, actionPresentReconfigure, false},
			{4, actionReconfigure, false},
			{2, actionPresentReconfigure, false},
		}},
		{"error status", []step{{6, actionSkip, true}, {0, actionSkip, true}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r surfaceRecovery
			for i, s := range tc.steps {
				got, err := r.next(s.status)
				if got != s.want || (err != nil) != s.err {
					t.Fatalf("step %d status %#x: got %d err %v, want %d err %v", i, s.status, got, err, s.want, s.err)
				}
			}
		})
	}
}
