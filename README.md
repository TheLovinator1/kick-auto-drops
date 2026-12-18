> [!WARNING]
> This repository was 100% created by an LLM, so it is slop. Use it at your own risk.

# KickAutoDrops

![Screenshot of the KickAutoDrops TUI application. The screen is split into two panels: a scrolling log on the left and a reward tree on the right. Log entries show the application pinging, handshaking with channel 74469958, making API GET requests to kick.com, and updating watch progress for streamer spoonkid (from 46.0 to 45.0 minutes remaining, a decrease of 1.0 minute watched). It also reports spoonkid is LIVE playing game 13, and that rewards like Kick + Rust Wallpaper Pattern have progress 1.0 and are already claimed. The right-side reward tree lists campaign rewards with their claim status: Kick + Rust Wallpaper Pack (no status shown), Kick + Rust Wallpaper Logo [Claimed], Kick + Rust Wallpaper Pattern [Claimed], Team CoconutB + Winnie Backpack [Claimed], Team Erobb + Angelaoreo M249 [0%], Team Oilrats + Trausi Gloves [Claimed], Team Spoonkid + Throat Pickaxe [62%], Team Willjum + Sinks Crossbow [Claimed], and Team hJune + Frost AR [0%]. A footer bar shows the time 13:53:08 over 10:46:00, the streamer name spoonkid, the status Watching..., and the hint Ctrl+S save logs to disk. The overall tone is functional and technical, displaying the automated drop collection process in real time.](.github/workflows/20260612_160903.webp)

This repository is a fork of the original [KickAutoDrops](https://github.com/PBA4EVSKY/kickautodrops), LLM was used to convert the Python codebase to Go, and add a TUI interface for easier use.

KickAutoDrops is a minimalist automation tool designed to efficiently collect Rust game drops from Kick.com without actually streaming any video or audio content. The application runs in the background, simulating stream viewing by interacting with Kick.com's API, allowing you to collect drops while saving bandwidth and system resources.

## Installation

### Option 1: Pre-built Binary

1. Download the latest binary for your platform from the [Releases](https://github.com/TheLovinator1/kickautodrops/releases) page
2. Extract the executable
3. Install a cookie export extension for your browser:
   - [Chrome](https://chromewebstore.google.com/detail/get-cookiestxt-locally/cclelndahbckbenkjhflpdbgdldlbecc)
   - [Firefox](https://addons.mozilla.org/en-US/firefox/addon/get-cookies-txt-locally/)
4. Go to [kick.com](https://kick.com), log in, and export all cookies using the extension
5. Place the exported `cookies.txt` file next to the executable
6. Run from terminal/command prompt

### Option 2: Build from Source

**Prerequisites:** [Go 1.26+](https://go.dev/dl/)

```bash
# Clone the repository
git clone https://github.com/TheLovinator1/kickautodrops.git

# Navigate to the directory
cd kickautodrops

# Build the binary
go build -o kickautodrops .

# Run it
./kickautodrops
```

## Usage

`-mode` selects which kind of drop campaign to farm. The streams themselves are
picked automatically from the active campaigns - you don't choose a streamer.

```bash
# Farm streamer-specific campaigns: the app watches their listed streamers when they are live
./kickautodrops -mode streamer

# Farm category-wide campaigns: the app picks live streams from each campaign's game category
./kickautodrops -mode general

# Restrict farming to one game category (13 = Rust)
./kickautodrops -mode general -category 13

# Prefer Rust, but farm other active campaigns when Rust has nothing watchable
./kickautodrops -mode general -priority 13

# Ordered preference: Rust first, then game 42, then everything else
./kickautodrops -mode general -priority 13,42
```

`-category` is optional. When omitted (the default), the category is taken from
each active drop campaign, so category-wide drops keep working even when the
default Rust campaign is not running.

`-priority` is optional and takes a comma-separated list of game/category IDs.
Prioritized games are checked first: if one has an active campaign with
watchable streams, it is farmed instead of lower-priority games. If nothing in
a prioritized game is farmable right now, the app keeps farming other drops
and retries the prioritized game on the next pass. In `-mode streamer`,
streamers from prioritized games are watched first.

Drops that cannot be finished before their campaign ends are skipped, so a
30-hour drop in a campaign with only a few hours left no longer blocks the
app. Within the same priority, shorter drops are watched first.

To find a game/category ID, browse <https://ttvdrops.lovinator.space/kick/games/>.

## Contact

If something breaks, contact me:

- **Email**: [tlovinator@gmail.com](mailto:tlovinator@gmail.com)
- **Discord**: [TheLovinator](https://discord.com/users/126462229892694018)

When reporting a bug, press `Ctrl+S` in the app to save the logs and include
them with your message.

## Long-running use

The app keeps farming until you stop it with `Ctrl+C`. Every two minutes it:

- refetches drop campaigns, so campaigns that go live later are picked up
  automatically - no restart needed;
- re-reads `cookies.txt`, so you can replace an expired cookie export while the
  app is running;
- syncs progress and claims completed rewards.

Campaigns that end disappear from the drop tree. In `-mode streamer`, when
there is nothing to watch the app farms general drops and returns to
streamer-specific drops as soon as new ones appear.
