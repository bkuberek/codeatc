# X151: Setup preflight and installer destinations

Setup now prints a newly generated owner token on failure only after that invocation
successfully saves its digest. An existing secrets file is not proof that a replacement
token was saved: binary lookup and unit preflight can still fail before the write.

The release installer checks all three binary destinations before replacing any of
them. A directory, including a symbolic link to a directory, causes a diagnostic and
a nonzero exit without replacing another binary. This avoids the directory-container
semantics of portable shell `mv`.

Regression tests reproduce the unsaved-token report and directory destinations for
each binary, both directly and through links. They use disposable homes and a local,
checksum-valid release fixture, with no real service manager or download. Both tests
fail on the unchanged base. The deployment and packaging specifications describe
the corrected behavior.
