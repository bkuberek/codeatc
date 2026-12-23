package discovery

// NotedLaunches returns how many launches the engine holds, for the tests that check when they are forgotten.
func (e *Engine) NotedLaunches() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.launch)
}

// AbandonedLanes returns how many lanes given up the engine remembers, for the tests that check when they are
// forgotten.
func (e *Engine) AbandonedLanes() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.abandoned)
}
