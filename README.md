# pint

One command for Homebrew and MacPorts on macOS, with output in the style of Paru
and Nala.

> [!WARNING]
> **This project is completely AI coded.** Every line, including the tests and this
> README, was written by an AI (Claude). pint installs, upgrades and removes
> software and runs `sudo` for MacPorts, so be cautious: look through the code
> before you trust it, and use `-n` to see a plan without running it.

## Install

You need [Homebrew](https://brew.sh), [MacPorts](https://www.macports.org/install.php),
or both, on macOS 13 or newer.

**With Homebrew** (use the full name, as Homebrew has an unrelated `pint`):

```
brew install gamer-h2/tap/pint
```

**Ready to run** (Apple silicon and Intel), next to `brew`:

```
curl -fL https://github.com/GAMER-H2/pint/releases/latest/download/pint-macos.tar.gz | tar xz -C "$(brew --prefix)/bin" pint
```

With only MacPorts, put it in `/usr/local/bin` instead:

```
sudo mkdir -p /usr/local/bin
curl -fL https://github.com/GAMER-H2/pint/releases/latest/download/pint-macos.tar.gz | sudo tar xz -C /usr/local/bin pint
```

**From source**, with Go 1.24 or newer:

```
git clone https://github.com/GAMER-H2/pint.git
cd pint
make install      # only MacPorts: make && sudo make install
```

The ready-made copy is not notarised by Apple. The commands above work as they are, but
macOS blocks a copy downloaded with a browser until you allow it in System Settings >
Privacy & Security. To uninstall, delete `pint` from where you put it, or use
`brew uninstall gamer-h2/tap/pint`.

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
  install both.
- History and settings are in `~/Library/Application Support/pint`.

For a menu bar app, see [PintPour](https://github.com/GAMER-H2/PintPour).

## Licence

[MIT](LICENSE)
