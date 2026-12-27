package console

// WithBoundListener reports the address owned by this Serve instance after migrations.
func WithBoundListener(report func(string)) Option {
	return func(o *options) { o.boundListener = report }
}
