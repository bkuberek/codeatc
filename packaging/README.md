# Packaging

How CodeATC reaches a machine without a build: a Homebrew formula and an install script. Both install the release archives that GoReleaser builds ([deployment.md, "Releases"](../docs/specs/deployment.md#releases)).

**Nothing here is published.** No tap exists, `https://codeatc.com/install.sh` is not served, and the repository `github.com/bkuberek/codeatc` has no release yet (the first is v0.3.0). The files are ready for the publish step of [proposal 0001, phase D](../docs/proposals/0001-portable-deployments.md#plan).

| File | What it is |
|---|---|
| `homebrew/codeatc.rb` | The formula, for a tap such as `<owner>/homebrew-tap` (as `Formula/codeatc.rb`) |
| `../scripts/install.sh` | The install script, served at `https://codeatc.com/install.sh` |
| `../scripts/install_test.go` | Tests of the script and a check of the formula against the archive names |

## The release archive

GoReleaser builds `codeatc_<version>_<os>_<arch>.tar.gz` for `os` `darwin` or `linux` and `arch` `amd64` or `arm64`, with `atc-tower`, `atcd`, `atc` and `lab` (a symbolic link to `atc`, kept until v0.4.0) at the archive root, and `checksums.txt` beside the archives. `<version>` has no leading `v`; the tag does (`v0.3.0`). Both files below depend on that naming, and `scripts/install_test.go` fails when `.goreleaser.yaml` stops using it.

## The Homebrew formula

`homebrew/codeatc.rb` installs the four files from the archive that matches the machine (`on_macos` and `on_linux`, each with `on_arm` and `on_intel`), depends on `tmux`, and tests `atc --version` and `atcd --version`. Its caveat points to `atc-tower setup local`.

For a release, the person who publishes it fills the formula before copying it into the tap:

1. Set `version` to the release's version, without the `v`.
2. Replace each `REPLACE_WITH_SHA256_<OS>_<ARCH>` with that archive's line from the release's `checksums.txt`. From a directory that holds `checksums.txt`:

   ```sh
   v=0.3.0
   for p in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do
     sum=$(awk -v f="codeatc_${v}_${p}.tar.gz" '$2 == f { print $1 }' checksums.txt)
     [ -n "$sum" ] || { echo "no checksum for $p" >&2; exit 1; }
     P=$(echo "$p" | tr 'a-z' 'A-Z')
     sed -i.bak "s/REPLACE_WITH_SHA256_$P/$sum/" packaging/homebrew/codeatc.rb
   done
   rm packaging/homebrew/codeatc.rb.bak
   ```

3. Check it with `brew style packaging/homebrew/codeatc.rb`. In the tap, `brew audit --strict codeatc`, `brew install codeatc` and `brew test codeatc` run the audit, the install and the formula's `test do`.

Until step 2, an install fails on the placeholder, so an unfilled formula cannot install an unchecked archive. GoReleaser's `brews` section could write and push this file on each release instead; `.goreleaser.yaml` does not use it, and switching means deleting the manual steps here.

## The install script

`scripts/install.sh` is POSIX `sh` with `set -eu`. It never calls `sudo`: a directory that is not writable is an error that names the `--prefix` flag.

```sh
curl -fsSL https://codeatc.com/install.sh | sh
curl -fsSL https://codeatc.com/install.sh | sh -s -- --version 0.3.0 --prefix "$HOME/bin" --dry-run
```

| Flag | Variable | Meaning |
|---|---|---|
| `--version VERSION` | `CODEATC_VERSION` | The release, with or without `v`. Default: the latest, from the `tag_name` of the repository's `releases/latest` in the GitHub API |
| `--prefix DIR` | `CODEATC_INSTALL_DIR` | The install directory, an absolute path. Default: `~/.local/bin` |
| `--dry-run` | | Prints every action, downloads nothing, writes nothing, and creates no directory. Without a version it prints that it would look up the latest release, and does not |
| `-h`, `--help` | | Prints usage |

Variables for tests and mirrors:

| Variable | Meaning |
|---|---|
| `CODEATC_DOWNLOAD_URL` | The directory that holds `codeatc_<version>_<os>_<arch>.tar.gz` and `checksums.txt`: an `https://` URL, a `file://` URL, or an absolute directory. Default: `https://github.com/bkuberek/codeatc/releases/download/v<version>`. Other schemes, `http://` included, are refused |
| `CODEATC_API_URL` | Where the latest release is looked up, in the form of the GitHub API's answer. Same schemes |
| `CODEATC_OS`, `CODEATC_ARCH` | The platform, in `uname`'s words or the archive's (`Linux`, `darwin`, `x86_64`, `amd64`, `arm64`, `aarch64`). Default: from `uname`. Anything else is refused |

What it does, in this order, and stops at the first failure with a message on standard error and exit status 1:

1. Parses the flags and variables and validates them: a flag wins over its variable, the prefix is absolute, the version looks like `0.3.0`, the platform is macOS or Linux on amd64 or arm64.
2. Makes a temporary directory (removed on exit, including on an interrupt) and resolves the latest version if none was given.
3. Downloads the archive and `checksums.txt` there, with `curl` or `wget` (https only), or copies them from a `file://` URL or a directory.
4. Compares the archive's sha256 (`sha256sum`, else `shasum -a 256`) with its line in `checksums.txt`. A mismatch, or no line, stops here: **nothing is written to the install directory before the checksum is verified**, and the directory is not even created.
5. Extracts `atc-tower`, `atcd` and `atc` (only those names) into the temporary directory.
6. Creates the install directory if needed, and installs each binary as a new file renamed into place, mode 0755, so a running binary is replaced rather than overwritten.
7. Links `lab` to `atc` in that directory. A `lab` that is a file, such as an old Lab Console binary, is left alone with a warning.
8. Prints the next steps: the `PATH` line if the directory is not on `PATH`, a note if `tmux` is missing, and `atc-tower setup local`.

Running it again installs the same or another version over the first. It does not touch services, the data directory or the configuration: `atc-tower setup local` does that, and after an upgrade the services are restarted as [docs/deployments/local.md](../docs/deployments/local.md) says.

To serve it, publish `scripts/install.sh` unchanged at `https://codeatc.com/install.sh` with `Content-Type: text/plain`. Its whole body is one `main "$@"` call at the end, so a download cut short runs nothing.

## Tests

```sh
go test ./scripts/
```

`scripts/install_test.go` builds a fake release in a temporary directory (a `.tar.gz` of tiny shell scripts and a matching `checksums.txt`) and runs `install.sh` against it through `CODEATC_DOWNLOAD_URL` into a throwaway prefix and `HOME`. It makes no network access. It covers:

- an install from a directory and from a `file://` URL, under each of `sh`, `dash` and `bash` that is installed, with the files, their executable bits, the `lab` link and `--version` of each binary checked;
- a second install over the first, an install with the variables and no flags, and the latest version through `CODEATC_API_URL`;
- a wrong checksum, a missing entry, a missing archive, an unsupported system or architecture, a bad version, `http://` and a relative prefix, each failing with its message and installing nothing;
- `--dry-run` writing and creating nothing;
- an old `lab` file kept;
- `shellcheck --shell=sh` over the script, when `shellcheck` is installed, and a check for bashisms and `sh -n`;
- the formula's archive names, tmux dependency, test and caveat against `.goreleaser.yaml`.

The tests skip when `sh` or `tar` is missing. They do not run `brew`: run `brew style` and `brew audit` as in the formula section above on a machine that has Homebrew.
