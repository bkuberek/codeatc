---
status: ready
priority: 2
labels: [terminal]
---
# G5 Clickable links in the terminal

Specs: console-api.md (the terminal page), terminal.md.

## Scope

Links printed in the terminal page (a URL a CLI prints, a pull request link) are not clickable today. Make them open in a new tab, `noopener` and `noreferrer`, with xterm.js's link handling (the web links addon, vendored with its license, or the built-in link provider). A long-press on a phone opens them too. OSC 8 hyperlinks count as well.

## Steps

- [ ] Spec: which links, how they open, OSC 8
- [ ] Vendor the addon (checksum and license) or use the link provider
- [ ] Desk click and phone tap open a new tab without a referrer
- [ ] Browser test on desk and phone
