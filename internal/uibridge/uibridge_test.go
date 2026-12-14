package uibridge

import "testing"

func TestRerenderAppHook(t *testing.T) {
	mu.Lock()
	prev := rerenderAppFunc
	rerenderAppFunc = nil
	mu.Unlock()
	t.Cleanup(func() {
		RegisterRerenderApp(prev)
	})

	// Unregistered and nil calls must be safe no-ops.
	RerenderApp(nil)
	RerenderApp("app")

	var got []any
	RegisterRerenderApp(func(app any) {
		got = append(got, app)
	})
	RerenderApp(nil)
	if len(got) != 0 {
		t.Fatalf("nil app invoked hook: %v", got)
	}
	token := new(int)
	RerenderApp(token)
	if len(got) != 1 || got[0] != token {
		t.Fatalf("hook got %v, want [%p]", got, token)
	}
}

func TestViewBuildsHook(t *testing.T) {
	mu.Lock()
	prev := viewBuildsFunc
	viewBuildsFunc = nil
	mu.Unlock()
	t.Cleanup(func() {
		RegisterViewBuilds(prev)
	})

	if n := ViewBuilds("h"); n != -1 {
		t.Fatalf("unregistered hook returned %d, want -1", n)
	}
	RegisterViewBuilds(func(h any) int { return len(h.(string)) })
	if n := ViewBuilds(nil); n != -1 {
		t.Fatalf("nil window returned %d, want -1", n)
	}
	if n := ViewBuilds("abc"); n != 3 {
		t.Fatalf("hook returned %d, want 3", n)
	}
}
