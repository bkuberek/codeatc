package console

import "time"

// WithBoundListener reports the address owned by this Serve instance after migrations.
func WithBoundListener(report func(string)) Option {
	return func(o *options) { o.boundListener = report }
}

// WithRecheckEvery sets how often an open stream looks for its session in the store.
func WithRecheckEvery(d time.Duration) Option { return func(o *options) { o.recheckEvery = d } }

// WithAfterAuthenticate runs fn between a streaming owner route's authentication and its hold on the session.
func WithAfterAuthenticate(fn func()) Option { return func(o *options) { o.afterAuth = fn } }
