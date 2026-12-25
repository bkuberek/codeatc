# F1 Proxy-header access

Branch `feat/proxy-header`. Specs: proposal 0001 ("Access"), deployment.md, security.md, and the architecture transport summary.

## Scope

Add the `proxy-header` access provider so a private fleet can use an authenticating reverse proxy without Tailscale. Add bootstrap environment settings, setup flags that persist across reruns, a readiness probe that uses a trusted source address, and a worked nginx fleet example. No database migration or tracker changes are needed.

## Decisions

- Keep the console listener on loopback. Trust only explicitly configured literal loopback IPs, normalized across IPv4-mapped IPv6, matched against the actual connection peer. Reject untrusted or malformed peers on every route before reading credentials or bodies. Forwarding headers never establish trust.
- Require an authenticated `X-` HTTP token header, excluding forwarding and real-IP headers, and exactly one nonempty owner identity. Reject duplicate and comma-joined identities and preserve the configured owner spelling. The proxy replaces client copies of the header.
- Require the owner login and a pinned HTTPS base URL. The existing owner token, scoped daemon credentials, owner session, cookie attributes, sign-in throttling, and Origin checks continue to apply. The proxy header alone never creates an owner session.
- Allow daemon requests through the proxy without interactive browser authentication; the console validates their enrollment or machine credentials. The example removes browser basic-auth credentials before forwarding and preserves daemon Bearer credentials.
- Treat a trusted source IP as a connection boundary, not process isolation. A process on the console machine can imitate a trusted loopback source; the same-user trust model and owner token remain necessary.

## Tests

New tests use synthetic HTTP requests, response recorders, and setup fakes, without a live proxy or identity service. They cover untrusted peers with spoofed forwarding and owner headers, IPv4 and IPv6, missing and duplicate identities, invalid configuration, setup persistence and readiness source selection, owner-token sign-in, secure session cookies, cross-origin mutations and WebSocket upgrades, and daemon enrollment and authenticated session opening without a browser identity.

- Focused Go tests with the race detector pass under a temporary `HOME`, as do the complete setup command and access-provider packages.
- `go test -race ./...`: the initial run failed in `TestABurstOfEventsIsOneUpload` (three uploads instead of one or two) and the setup end-to-end build (it overlapped addition of the readiness helper). Both tests pass on a targeted rerun after the source stopped changing. Every other package, including the store, passes.
- `ATC_BROWSER_TESTS=1 go test -tags browser ./internal/integration/browser/`, with Chromium configured: the initial run failed only `TestTheRadarDrawsAThousandBlips` (118.6 ms against a 100 ms update limit). That test passes on an isolated rerun. No browser tests were changed.
- `node --test web/app/*.test.js`: 286 tests pass.
- `mise x golangci-lint@2.15.0 -- golangci-lint run`: zero issues.

## Not done

The three-machine and phone fleet release checks require an operator's actual private fleet. The worked example lists those checks; synthetic request tests do not certify them. nginx is not installed in the test environment, so its example configuration has not been validated with `nginx -t`. No UI change or screenshot is required.
