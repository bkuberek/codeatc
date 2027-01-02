package console

import "testing"

func TestBrowserConnectionsAreCountedAndReleasedOnce(t *testing.T) {
	h := newHub()
	if h.HasBrowsers() {
		t.Fatal("browser without a stream")
	}
	first, second := h.BrowserOpened(), h.BrowserOpened()
	first()
	first()
	if !h.HasBrowsers() {
		t.Fatal("one browser hid the other")
	}
	second()
	if h.HasBrowsers() {
		t.Fatal("browser survived both disconnects")
	}
}
