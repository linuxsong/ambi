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
