package webgpu

import (
	"errors"
	"fmt"
)

// Stage identifies which phase of GPU initialization or rendering failed.
type Stage uint8

const (
	StageUnknown Stage = iota
	StageLibrary
	StageAdapter
	StageDevice
	StageSurface
	StageDeviceLost
)

// String returns the canonical lowercase stage name.
func (s Stage) String() string {
	switch s {
	case StageLibrary:
		return "library"
	case StageAdapter:
		return "adapter"
	case StageDevice:
		return "device"
	case StageSurface:
		return "surface"
	case StageDeviceLost:
		return "device-lost"
	default:
		return fmt.Sprintf("stage(%d)", uint8(s))
	}
}

// StageError attaches a GPU failure stage to an underlying error.
type StageError struct {
	Stage Stage
	Err   error
}

func (e *StageError) Error() string {
	if e == nil {
		return "<nil>"
	}
	if e.Err == nil {
		return "gpu: " + e.Stage.String() + " failure"
	}
	return e.Err.Error()
}

func (e *StageError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// WrapStage tags err with stage unless err is nil or already carries a
// non-unknown StageError.
func WrapStage(stage Stage, err error) error {
	if err == nil || stage == StageUnknown {
		return err
	}
	if _, ok := StageOf(err); ok {
		return err
	}
	return &StageError{Stage: stage, Err: err}
}

// ForceStage wraps err with stage even if an inner error carries a different
// stage (for example escalating a surface or device error to StageDeviceLost).
func ForceStage(stage Stage, err error) error {
	if err == nil || stage == StageUnknown {
		return err
	}
	return &StageError{Stage: stage, Err: err}
}

// StageOf returns the outermost non-unknown Stage attached to err, if any.
func StageOf(err error) (Stage, bool) {
	for cur := err; cur != nil; {
		var se *StageError
		if !errors.As(cur, &se) {
			return StageUnknown, false
		}
		if se.Stage != StageUnknown {
			return se.Stage, true
		}
		cur = se.Unwrap()
	}
	return StageUnknown, false
}
