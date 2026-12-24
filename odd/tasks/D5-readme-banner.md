---
status: landed
---
# D5 README banner and social preview

Branch `docs/readme-banner`. Specs: architecture.md (the scripts), demo.md ("Recording", where the media live).

## Scope

The repository's face on GitHub, in the brand's night-shift style:

1. `.github/social-preview.svg` and the PNG that `scripts/render-social-preview.sh` draws from it (1280 × 640, about
   115 KB): the lockup, "Air traffic control for coding agents", the subline, and a radar scope with two flights and a
   radio line. GitHub takes a social preview only from a person, in Settings, under "Social preview"; its API cannot
   set it, so the owner uploads the PNG there.
2. `docs/assets/banner-light.svg` and `banner-dark.svg` (1280 × 400), shown at the top of the README with `<picture>`
   and `prefers-color-scheme`, with alt text.
3. Six shields.io badges under the banner: CI on `main`, the latest release, the licence, the Go version from
   `go.mod`, the Homebrew command and the website.
4. A one-line pitch, and the Sessions page's poster from `atc-tower demo` in each scheme. The rest of the README is
   unchanged.

## Decisions

- **Every text is outlined.** The SVGs carry paths drawn from Space Grotesk Bold and JetBrains Mono 500 (SIL OFL 1.1)
  and the brand's lockup, so they render the same with no font installed and load nothing: GitHub serves README
  images through its image proxy and would not load a web font anyway. They hold no script, link or `<text>`. The
  cost is size: about 50 KB each, most of it the outlines.
- **The light banner keeps the scope on Paper.** The brand puts screens on Night in both schemes, but a dark slab on a
  white page reads as a hole; the light banner draws the scope in the on-light colours (Ink 200 rings, Radar 600,
  Beacon 600 and 800 for text) instead.
- **Badges use the brand where shields allows**: the label is Ink 700 (`#1A2640`), which stays visible on GitHub's
  light and dark pages, and the value is Radar, Beacon, Sky or Ink 300. The CI badge keeps shields' status colours,
  which mean something. There is no coverage badge: no coverage is published.
- **The README's heading is the banner.** The `# CodeATC` line became an `<h1>` that holds the banner, so the page
  keeps one top-level heading and its text is the image's alt text.
- **Two posters in the repository.** demo.md kept all media out of the repository; it now names the exception: the
  Sessions page's 720 px poster in each scheme, about 25 KB each, for the README.
- **The Homebrew badge links to `packaging/README.md`**, which explains the formula, rather than to the tap's
  repository.

## Tests

- `scripts/render-social-preview.sh` wrote a 1280 × 640 PNG of 115 KB with CairoSVG (no `rsvg-convert` here).
- Each badge URL answered from shields.io with the expected title: `CI` (the status of the last run on `main`),
  `release: no releases found` (until the first release), `license: Apache-2.0`, `Go: v1.26.12`,
  `brew: <owner>/tap/codeatc`, `website: codeatc.com`.
- The README rendered through GitHub's Markdown API in the repository's context, and screenshots of it in the light
  and the dark scheme with the Playwright headless shell, show the right banner and poster for each scheme.
- `make hygiene` with the private denylist.

## Not done

- Uploading the social preview: only a person can, in the repository's Settings.
- The Homebrew badge names a command that works once the formula is published to the tap; until then the README's
  Install section says the tap is planned.
- The website badge links to `https://codeatc.com`, which does not resolve yet.
