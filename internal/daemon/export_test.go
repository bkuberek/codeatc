package daemon

// ShortName exposes shortName to the tests of package daemon_test.
func ShortName(host string) string { return shortName(host) }
