package terminal

// OpenPanes is how many pane relays the module holds open: one per session with a viewer, until it has had none for
// the idle close.
func OpenPanes(m *Module) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.panes)
}
