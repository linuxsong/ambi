//go:build windows

package win32

import (
	"context"
	"testing"
	"time"

	"github.com/linuxsong/ambi/internal/platform"
)

type blockedShareImage struct {
	platform.PendingImage
	waiting chan struct{}
}

func (i blockedShareImage) Done() <-chan struct{} {
	close(i.waiting)
	return nil
}

func TestShareReplacementCancelsPreparation(t *testing.T) {
	p := &plat{}
	parent, cancel := context.WithCancel(t.Context())
	defer cancel()
	old := p.beginShare(parent, 1, nil)
	other := p.beginShare(parent, 2, nil)
	image := blockedShareImage{waiting: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		_, err := prepareWinRTSharePayload(platform.ClipboardData{Image: image}, old)
		result <- err
	}()
	select {
	case <-image.waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("preparation did not start")
	}
	next := p.beginShare(parent, 1, nil)
	if old.ctx.Err() != context.Canceled || old.doneErr != platform.ErrCanceled {
		t.Fatal("replacement did not synchronously cancel the old session")
	}
	if parent.Err() != nil || next.ctx.Err() != nil || other.ctx.Err() != nil {
		t.Fatal("replacement canceled an unrelated context")
	}
	select {
	case err := <-result:
		if err != platform.ErrCanceled {
			t.Fatalf("preparation returned %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("old preparation is still waiting")
	}
	p.endShare(next, nil)
	if next.ctx.Err() != context.Canceled || next.doneErr != nil {
		t.Fatal("normal completion did not release the session context")
	}
	p.endShare(other, nil)
}

func TestShareLinkAndText(t *testing.T) {
	const a, b, c = "https://example.com/a", "https://example.com/b", "https://example.com/c"
	for _, tc := range []struct {
		text       string
		urls       []string
		link, body string
	}{
		{"", nil, "", ""},
		{"notes\r\n", []string{" ", ""}, "", "notes\r\n"},
		{"", []string{a}, a, ""},
		{"notes\n", []string{a}, a, "notes\n"},
		{"参考资料", []string{a, b}, a, "参考资料\n" + b},
		{"", []string{a, b, c}, a, b + "\n" + c},
		{"notes\r\n\r\n", []string{"", " " + a, " ", b + " ", "", c}, a, "notes\n" + b + "\n" + c},
		{"\n", []string{a, b, b}, a, b + "\n" + b},
	} {
		link, body := shareLinkAndText(tc.text, tc.urls)
		if link != tc.link || body != tc.body {
			t.Errorf("shareLinkAndText(%q, %q) = (%q, %q), want (%q, %q)", tc.text, tc.urls, link, body, tc.link, tc.body)
		}
	}
}

func TestWin32SharePreparedHasText(t *testing.T) {
	const u1, u2 = "https://example.com/1", "https://example.com/2"
	cases := []struct {
		name           string
		text           string
		hasText        bool
		urls           []string
		wantLink       string
		wantBody       string
		wantOutHasText bool
		wantPrepHas    bool
	}{
		{
			name:           "explicit-empty-text",
			text:           "",
			hasText:        true,
			wantLink:       "",
			wantBody:       "",
			wantOutHasText: true,
			wantPrepHas:    true,
		},
		{
			name:           "legacy-non-empty-text-without-flag",
			text:           "hello",
			hasText:        false,
			wantLink:       "",
			wantBody:       "hello",
			wantOutHasText: true,
			wantPrepHas:    true,
		},
		{
			name:           "empty-without-flag-or-urls",
			text:           "",
			hasText:        false,
			wantLink:       "",
			wantBody:       "",
			wantOutHasText: false,
			wantPrepHas:    false,
		},
		{
			name:           "overflow-second-url-sets-has-text",
			text:           "",
			hasText:        false,
			urls:           []string{u1, u2},
			wantLink:       u1,
			wantBody:       u2,
			wantOutHasText: true,
			wantPrepHas:    true,
		},
		{
			name:           "explicit-empty-text-with-single-url",
			text:           "",
			hasText:        true,
			urls:           []string{u1},
			wantLink:       u1,
			wantBody:       "",
			wantOutHasText: true,
			wantPrepHas:    true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			link, body, outHasText := buildWinShareText(tc.text, tc.hasText, tc.urls)
			if link != tc.wantLink || body != tc.wantBody || outHasText != tc.wantOutHasText {
				t.Fatalf("buildWinShareText(%q, %v, %q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.text, tc.hasText, tc.urls, link, body, outHasText, tc.wantLink, tc.wantBody, tc.wantOutHasText)
			}
			prepFromBuild := &winSharePrepared{text: body, hasText: outHasText}
			if got := prepFromBuild.hasShareText(); got != tc.wantPrepHas {
				t.Fatalf("prepFromBuild.hasShareText() = %v, want %v", got, tc.wantPrepHas)
			}
			// Verify backward compatibility when callers construct winSharePrepared
			// directly with text only (hasText left false).
			directPrep := &winSharePrepared{text: tc.text, hasText: tc.hasText}
			wantDirect := tc.hasText || tc.text != ""
			if got := directPrep.hasShareText(); got != wantDirect {
				t.Fatalf("directPrep.hasShareText() = %v, want %v", got, wantDirect)
			}
		})
	}
}
