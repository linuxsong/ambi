package wayland

import (
	"math"
	"time"
)

const (
	defaultTrayPanelWidth       float32 = 320
	defaultTrayPanelHeight      float32 = 420
	waylandSuppressToggleWindow         = 250 * time.Millisecond
)

func normalizeTrayPanelSize(width, height float32) (float32, float32) {
	if width <= 0 {
		width = defaultTrayPanelWidth
	}
	if height <= 0 {
		height = defaultTrayPanelHeight
	}
	return width, height
}

func ceilTrayPanelDimension(v float32) int32 {
	return max(1, int32(math.Ceil(float64(v))))
}

func shouldConsumeWaylandSuppressToggle(now, until time.Time, panelHidden bool) bool {
	return panelHidden && !until.IsZero() && now.Before(until)
}

// A leave followed by an enter on the same seat was an internal focus
// transfer. Clear only the deadline that leave armed, even if another
// seat has since dismissed the same panel.
type trayFocusLoss struct {
	deadline *time.Time
	armed    time.Time
}

func (loss *trayFocusLoss) enter() {
	if loss.deadline != nil && *loss.deadline == loss.armed {
		*loss.deadline = time.Time{}
	}
	*loss = trayFocusLoss{}
}
