# uPlot, vendored

The console draws its charts with [uPlot](https://github.com/leeoniya/uPlot) (MIT license), embedded in the
`lab-console` binary. The UI loads nothing from a CDN.

This directory holds the release files once they are vendored:

| File | From the release |
|---|---|
| `uPlot.iife.min.js` | `dist/uPlot.iife.min.js` |
| `uPlot.min.css` | `dist/uPlot.min.css` |
| `LICENSE` | `LICENSE` |
| `SHA256SUMS` | written by `scripts/vendor-uplot.sh`, checked by `TestVendoredUPlotMatchesItsChecksums` |

**Status.** uPlot 1.6.32 is vendored here from the npm tarball, verified against the registry's sha512 integrity hash. `web/usage/charts.js` falls back to its own small canvas renderer only if the files are missing. To update the release, change `VERSION` in the script, remove these files deliberately, and run from the repository root on a machine with network access:

```sh
scripts/vendor-uplot.sh        # fetches uPlot 1.6.32, writes the files and SHA256SUMS here
git add web/vendor/uplot
```

The script refuses to overwrite files whose checksums differ from `SHA256SUMS`, so a refresh is a deliberate act:
change the version in the script, delete the old files, and run it again.
