---
status: blocked
priority: 3
labels: [release]
depends_on: "the owner: serve install.sh at codeatc.com"
---
# D2 Serve install.sh at codeatc.com

Specs: deployment.md ("Releases"), plan.md (D2).

## Scope

The install script at `https://codeatc.com/install.sh`, from the latest release, so the one-line install needs no release tag in its URL. Waits on the owner's decision to serve it from the website.

## Steps

- [ ] The owner decides
- [ ] The website serves the latest release's script, rebuilt with each release
- [ ] README and the install page use the short URL
