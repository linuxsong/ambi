//go:build !ambi_metrics

package core

import "time"

type appProfile struct{}
type startupTimeline struct{}

func noteRunEnter() startupTimeline                                    { return startupTimeline{} }
func (*startupTimeline) notePlatformStart()                            {}
func (*startupTimeline) notePlatformEnd()                              {}
func (*startupTimeline) noteFontEnd()                                  {}
func shouldPreinitFontsForProfile() bool                               { return false }
func (*App) startProfile()                                             {}
func (*App) stopProfile()                                              {}
func (*App) profileAttachStartup(startupTimeline)                      {}
func (*App) profileReady()                                             {}
func (*App) profileWindowOpenStart() time.Time                         { return time.Time{} }
func (*App) profileAttachWindow(*Window, time.Time)                    {}
func (*Window) profileFirstSubmitReceipt(uint64, renderMetricsReceipt) {}
