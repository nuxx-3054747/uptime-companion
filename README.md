# Uptime companion

A small app that runs beside your game of [Uptime](https://store.steampowered.com/app/4813880) and tells the [Uptime alert service](https://uptime.nuxx.lol) what's happening, so it can send you an alert when an incident opens or gets worse, or when your game stops reporting.

It only reads from the game. It never changes the game, and it accepts no connections.

## Install

**macOS**, with Homebrew:

```sh
brew install --cask nuxx-3054747/tap/uptime-companion
```

**macOS or Linux**, without Homebrew:

```sh
curl -fsSL https://uptime.nuxx.lol/install.sh | sh
```

**Windows**, in PowerShell:

```powershell
powershell -ExecutionPolicy Bypass -c "irm https://uptime.nuxx.lol/install.ps1 | iex"
```

Both install scripts are in this repository ([install.sh](install.sh), [install.ps1](install.ps1)). They download the release for your computer, check it against the release's `checksums.txt`, and put a single file in your user folder. They don't need administrator rights, and they don't start anything.

You can also download a file from [Releases](https://github.com/nuxx-3054747/uptime-companion/releases) yourself. On Windows, SmartScreen will warn about an unrecognized app the first time; choose **More info**, then **Run anyway**. On macOS, a file downloaded in a browser is blocked because the app isn't signed by Apple, so use one of the commands above.

### Why it isn't signed

Signing costs money every year on macOS and Windows, and this is a free hobby project. To make up for it:

- The whole source is here, and every release is built from it by [GitHub Actions](.github/workflows/release.yml), not on someone's computer.
- Every release has a `checksums.txt`, and the install scripts refuse a file that doesn't match it.
- Every file has a build provenance attestation. To check that a file was built here, from this source:

  ```sh
  gh attestation verify uptime-companion_darwin_arm64.tar.gz --repo nuxx-3054747/uptime-companion
  ```

## Use

```sh
uptime-companion
```

The first time, it shows a code. Enter it at [uptime.nuxx.lol/pair](https://uptime.nuxx.lol/pair) while signed in, and this computer is paired with your account. After that, start it whenever you play and leave it running; press Ctrl+C to stop it.

| Option            | Does                                                            |
| ----------------- | --------------------------------------------------------------- |
| `-unpair`         | Forgets this computer's pairing and exits.                      |
| `-game <address>` | Where the game's local API is. Default `http://127.0.0.1:9875`. |
| `-version`        | Prints the version.                                             |

## What it reads, sends and keeps

**From the game**, through its local API on this computer, every 5 seconds, using only GET requests: whether the game is running and a world is loaded, whether it's paused, the game version, and the open incidents.

**To the alert service** (`https://uptime.nuxx.lol`, HTTPS only), every 30 seconds, or straight away when something changes:

- Whether the game is running, paused, has no world loaded, or has stopped.
- The time in the game, the site's name, cash, reputation and number of customers.
- For each open incident, up to a limit: its number, type, severity, when in the game it started, the game's message for it, and the customers and revenue per hour affected.
- The companion's version and the game's version.

**When pairing**, once: this computer's name (its hostname), its system (Windows, macOS or Linux), and the companion's version, so you can tell your computers apart on the website.

Nothing else is read or sent: no files, no other programs, no hardware or network details beyond what any web request carries (such as your IP address).

**On this computer** it keeps one thing: the token that proves this computer is paired. It goes in the system keychain (Keychain on macOS, Credential Manager on Windows, the Secret Service on Linux). Where there is none, such as a Linux server, it goes in a file only your user can read, in your config folder under `uptime-companion`. `-unpair` deletes it.

## Uninstall

- Homebrew: `brew uninstall --cask uptime-companion`
- macOS or Linux script: `rm ~/.local/bin/uptime-companion`
- Windows script: delete `%LOCALAPPDATA%\Programs\uptime-companion`, and remove it from your PATH in Settings if you like.

To remove the pairing too, remove the computer on the website, and run `uptime-companion -unpair` before deleting the file.

## Build it yourself

With [Go](https://go.dev/dl/) installed:

```sh
go build -o uptime-companion .
go test ./...
```

The JSON files in `testdata/protocol` are examples of every message. The service's own tests read the same files, so the two sides can't drift apart.

## About this repository

This is a read-only copy of the companion's folder in the alert service's main repository, which is private. It's updated automatically, so pull requests can't be merged here, but issues are welcome.

## License

[GPL-3.0](LICENSE). You may use, change and share it, and anything you share that's built from it must be shared under the same license, with its source.
