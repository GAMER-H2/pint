# pint

One command for Homebrew and MacPorts on macOS, with output in the style of Paru
and Nala.

> [!WARNING]
> **This project is completely AI coded.** Every line, including the tests and this
> README, was written by an AI (Claude). pint installs, upgrades and removes
> software and runs `sudo` for MacPorts, so be cautious: look through the code
> before you trust it, and use `-n` to see a plan without running it.

## Install

You need:

- macOS with [Homebrew](https://brew.sh), [MacPorts](https://www.macports.org/install.php), or both
- Go 1.24 or newer to build it (`brew install go` or `sudo port install go`)

```
git clone https://github.com/GAMER-H2/pint.git
cd pint
make install
```

This puts `pint` next to `brew`. Without Homebrew it goes in `/usr/local/bin`, which
needs `make && sudo make install`. Add `PREFIX=/some/dir` to choose another place.
`make uninstall` removes it.

## Use

| Command | What it does |
| --- | --- |
| `pint NAME` | Search everywhere, then pick by number to install |
| `pint se NAME` | Search only |
| `pint in NAME` | Install by exact name, asking which source if several have it |
| `pint rm NAME` | Remove, along with dependencies nothing else needs |
| `pint up` | Refresh, upgrade and clean up everything |
| `pint ls` | List what you installed |
| `pint info NAME` | Show details from every source |
| `pint hold NAME` | Keep a package at its current version (`unhold` to undo) |

`pint help` lists the rest.

- Pick from menus with `1 2 3`, `1-3` or `^4` (all but 4).
- Name a source with `brew/NAME`, `cask/NAME`, `port/NAME` or `user/tap/NAME`.
- `-n` shows the plan and stops. `-y` answers yes to the final question.
- For tab completion, see `pint completion fish`, `zsh` or `bash`.

## Good to know

- **`pint up` cleans up by default.** It removes unused dependencies, old versions
  and all cached downloads. Skip that with `--no-clean`.
- Before upgrading, it shows news, known vulnerabilities, open Homebrew issues,
  major version changes and apps that are open. MacPorts' open tickets are not checked.
- Apps that update themselves are skipped unless you add `--greedy`.
- Sizes marked `~` are estimates.
- MacPorts has no hold feature, so held ports are only held by `pint up`.
- Homebrew has an unrelated formula also called `pint` (a Prometheus linter). Don't
  install both in the same place.
- History and settings are in `~/Library/Application Support/pint`.

For a menu bar app, see [PintPour](https://github.com/GAMER-H2/PintPour).
