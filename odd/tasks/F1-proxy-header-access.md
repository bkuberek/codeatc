---
status: queued
priority: 3
labels: [access]
---
# F1 Proxy-header access

Specs: proposal 0001 ("Access"), deployment.md, security.md.

## Scope

The `proxy-header` access provider: the console trusts an identity header from an authenticating reverse proxy on a configured address, and a fleet example without Tailscale.

## Steps

- [ ] Spec: trusted proxy addresses, the header, refusals
- [ ] Provider and tests, including a spoofed header from an untrusted address
- [ ] The fleet example behind a reverse proxy
- [ ] The fleet release checks pass without Tailscale
