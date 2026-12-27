package gpu

import (
	"testing"

	"github.com/linuxsong/ambi/internal/gpu/webgpu"
)

func TestSurfaceRecoveryStates(t *testing.T) {
	type step struct {
		acquire        webgpu.SurfaceStatus
		present        webgpu.SurfaceStatus // 0 skips onPresent
		consumePending bool                 // simulates Render's entry configure consuming reconfigurePending
		wantAction     surfaceAction
		wantAcqErr     bool
		wantPresErr    bool
		wantPending    bool
		wantSubopt     bool
		wantFailures   int
	}
	cases := []struct {
		name  string
		steps []step
	}{
		{
			name: "optimal",
			steps: []step{
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent},
			},
		},
		{
			name: "acquire suboptimal defers reconfigure once per episode",
			steps: []step{
				{acquire: webgpu.SurfaceStatusSuboptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent, wantPending: true, wantSubopt: true},
				{acquire: webgpu.SurfaceStatusSuboptimal, present: webgpu.SurfaceStatusSuboptimal, consumePending: true, wantAction: actionPresent, wantPending: false, wantSubopt: true},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent}, // double optimal ends the episode
				{acquire: webgpu.SurfaceStatusSuboptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent, wantPending: true, wantSubopt: true},
			},
		},
		{
			name: "present suboptimal defers reconfigure once until double optimal",
			steps: []step{
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusSuboptimal, wantAction: actionPresent, wantPending: true, wantSubopt: true},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusSuboptimal, consumePending: true, wantAction: actionPresent, wantPending: false, wantSubopt: true},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent},
			},
		},
		{
			name: "timeout and occluded skip without counting on acquire or present",
			steps: []step{
				{acquire: webgpu.SurfaceStatusTimeout, wantAction: actionSkip},
				{acquire: webgpu.SurfaceStatusOccluded, wantAction: actionSkip},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusTimeout, wantAction: actionPresent},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOccluded, wantAction: actionPresent},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent},
			},
		},
		{
			name: "outdated reconfigures, lost recreates, and acquire optimal does not clear failures",
			steps: []step{
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 1},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOutdated, wantAction: actionPresent, wantPending: true, wantFailures: 2},
				{acquire: webgpu.SurfaceStatusLost, wantAction: actionRecreate, wantFailures: 3},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOutdated, wantAction: actionPresent, wantPresErr: true, wantPending: false, wantFailures: 4},
			},
		},
		{
			name: "outdated present circuit breaker clears reconfigurePending",
			steps: []step{
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOutdated, wantAction: actionPresent, wantPending: true, wantFailures: 1},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOutdated, consumePending: true, wantAction: actionPresent, wantPending: true, wantFailures: 2},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOutdated, consumePending: true, wantAction: actionPresent, wantPending: true, wantFailures: 3},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOutdated, wantAction: actionPresent, wantPresErr: true, wantPending: false, wantFailures: 4},
			},
		},
		{
			name: "more than three consecutive acquire failures is an error",
			steps: []step{
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 1},
				{acquire: webgpu.SurfaceStatusLost, wantAction: actionRecreate, wantFailures: 2},
				{acquire: webgpu.SurfaceStatusTimeout, wantAction: actionSkip, wantFailures: 2},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 3},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionSkip, wantAcqErr: true, wantFailures: 4},
				{acquire: webgpu.SurfaceStatusLost, wantAction: actionSkip, wantAcqErr: true, wantFailures: 5},
			},
		},
		{
			name: "presented optimal or suboptimal resets the failure budget",
			steps: []step{
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 1},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 2},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 3},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusSuboptimal, wantAction: actionPresent, wantPending: true, wantSubopt: true, wantFailures: 0},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 1},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 2},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 3},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent, wantFailures: 0},
			},
		},
		{
			name: "hard recovery clears suboptimal episode and pending flag",
			steps: []step{
				{acquire: webgpu.SurfaceStatusSuboptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent, wantPending: true, wantSubopt: true},
				{acquire: webgpu.SurfaceStatusOutdated, wantAction: actionReconfigure, wantFailures: 1},
				{acquire: webgpu.SurfaceStatusSuboptimal, present: webgpu.SurfaceStatusOptimal, wantAction: actionPresent, wantPending: true, wantSubopt: true, wantFailures: 0},
			},
		},
		{
			name: "error and unknown statuses return errors",
			steps: []step{
				{acquire: webgpu.SurfaceStatusError, wantAction: actionSkip, wantAcqErr: true},
				{acquire: 0, wantAction: actionSkip, wantAcqErr: true},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusLost, wantAction: actionPresent, wantPresErr: true},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatusError, wantAction: actionPresent, wantPresErr: true},
				{acquire: webgpu.SurfaceStatusOptimal, present: webgpu.SurfaceStatus(99), wantAction: actionPresent, wantPresErr: true},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var r surfaceRecovery
			for i, s := range tc.steps {
				if s.consumePending {
					r.reconfigurePending = false
				}
				got, err := r.onAcquire(s.acquire)
				if got != s.wantAction || (err != nil) != s.wantAcqErr {
					t.Fatalf("step %d onAcquire(%#x): got (%d, %v), want (%d, err=%v)", i, s.acquire, got, err, s.wantAction, s.wantAcqErr)
				}
				if s.present != 0 {
					perr := r.onPresent(s.acquire, s.present)
					if (perr != nil) != s.wantPresErr {
						t.Fatalf("step %d onPresent(%#x, %#x): err=%v, wantErr=%v", i, s.acquire, s.present, perr, s.wantPresErr)
					}
				}
				if r.reconfigurePending != s.wantPending || r.suboptimalSeen != s.wantSubopt || r.failures != s.wantFailures {
					t.Fatalf("step %d state = %+v, want pending=%v subopt=%v failures=%d",
						i, r, s.wantPending, s.wantSubopt, s.wantFailures)
				}
			}
		})
	}
}
