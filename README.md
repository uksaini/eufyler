# Eufyler

Eufyler is a small desktop application for viewing and exporting supported encrypted camera SD-card recordings. It opens in your browser and runs entirely on your computer.

Select the SD card folder, enter the camera’s serial number, and browse the footage. Mark a start and end time to export a single MP4, including clips that span multiple recording files.

**Compatibility:** Eufyler supports a specific recording format. Check [supported recordings](#supported-recordings) before using it with a different camera or firmware.

## Why it exists

An SD card can contain hours of footage without any files that a normal video player can open. In the supported storage format, recordings are split across timestamp-named files, parts of the video are encrypted, and separate index files describe where to seek.

Changing a filename to `.mp4` does not decrypt the video or create a playable container. Extracting a useful clip requires reading the storage format, unlocking the video, and joining the relevant sections.

Eufyler handles those steps through a local timeline and playback viewer. You can preview footage before exporting it, without waiting for the entire card to be decrypted.

## What you can do

- **Browse by date.** See how much footage is available each day and where recording gaps occur.
- **Watch on demand.** Play, seek, change playback speed, and listen to the recorded audio.
- **Select a range.** Set start and end points on the timeline, drag the handles, or enter exact dates and times.
- **Export an MP4.** Join the selected footage while preserving the compressed video and audio without re-encoding.
- **Find event clips.** See compatible recordings found in separate event folders.

## Getting started

Download the appropriate archive from this repository’s **Releases** page, extract it, and launch the application.

| Computer | Archive | Launch |
| --- | --- | --- |
| macOS 13+, Apple silicon or Intel | `Eufyler-macOS-universal.zip` | Open `Eufyler.app` |
| Windows, x64 | `Eufyler-Windows-x64.zip` | Open `Eufyler.exe` |
| Windows, ARM64 | `Eufyler-Windows-arm64.zip` | Open `Eufyler.exe` |
| Linux, x64 | `Eufyler-Linux-x64.tar.gz` | Run `./eufyler` |
| Linux, ARM64 | `Eufyler-Linux-arm64.tar.gz` | Run `./eufyler` |

The packaged application does not require Python, Node.js, Go, FFmpeg, or an internet connection. It automatically opens your default browser. Keep the application running while you use the viewer; choose **Quit Eufyler** from the app menu when finished.

On macOS, `Run Eufyler.command` is also available as a Terminal launcher. If the native folder picker is unavailable, choose **Enter a folder path instead**.

The browser must support H.264/AAC MP4 playback through Media Source Extensions. Desktop Chrome is tested. Mac Apple silicon is the directly tested platform; the Intel Mac, Windows, and Linux builds are cross-compiled and need further native testing. Mac builds are ad hoc signed rather than notarized, and Windows builds are not publisher-signed, so downloaded copies may trigger operating-system trust prompts.

## Using Eufyler

1. **Choose your card.** Select the entire SD card or a folder containing a copy of its contents. Individual recording-date folders also work. Eufyler verifies the files and builds a list of dates and available footage.
2. **Enter the serial number.** Use the camera’s 16-character serial number, found on its label or in its device information. Eufyler derives the keys and checks them against the recordings.
3. **Browse the footage.** Choose a date, click the timeline, or enter a time. Playback decrypts a short buffer as needed.
4. **Mark your clip.** Move the playhead to the beginning and select **Set start**, then move to the end and select **Set end**. Drag the handles to refine the selection. Short selections zoom in automatically.
5. **Export.** Select **Export footage**. The selected range is already filled in; adjust the dates, times, or clip length if needed, then prepare and save the MP4.

Recording gaps are skipped during playback and export. The export dialog shows how much footage is actually available within the selected range.

Times in the viewer use your browser’s local timezone. Export filenames use UTC. Animations respect the system’s reduced-motion preference.

Keyboard shortcuts: **Space** plays or pauses, **← / →** skips ten seconds, and **I / O** sets the selection start or end. When a range handle has focus, arrow keys adjust it by one second; hold **Shift** for ten-second adjustments.

## How it works

The process has four stages:

1. **Index.** Read recording headers and seek indexes to establish dates, durations, and available intervals. Missing or invalid seek indexes are reconstructed in memory.
2. **Unlock.** Combine the camera serial number with encryption codes stored in the recordings to derive the media keys, then check the result against the video.
3. **Preview.** Decrypt the necessary portions of the video and assemble small playable MP4 segments for the browser. The whole card does not need to be converted first.
4. **Export.** Read the selected interval, join footage across recording files, and write a normal MP4 containing the original compressed video and audio.

The application is a self-contained Go executable with an embedded HTML, CSS, and JavaScript interface. A local HTTP server connects the browser to the recording reader and MP4 writer. No external decryption program or media converter is required at runtime.

## Fully local

- The server listens only on `127.0.0.1`, using a random session token and host/origin checks.
- Source recordings are opened read-only.
- The serial number and derived keys stay in memory and are not saved in application settings.
- Processing runs on your computer, without remote services, telemetry, or externally hosted interface assets.
- Temporary exports are removed on normal quit. An abrupt shutdown can leave temporary export files in the operating system’s temporary directory. Saved downloads remain in the location chosen by your browser.

## Supported recordings

The current adapter supports:

| Part | Supported format |
| --- | --- |
| Storage layout | Timestamp-named files, usually in date/hour folders |
| Recording container | 112-byte record headers |
| Video and audio | H.264 video with AAC audio |
| Encryption | v1 media-key derivation |
| Unfinished recordings | `.tmp` files whose stored frames are complete |

XZYH containers, including their `.dat` and `.zxvideo` recordings, HEVC video, and other storage or encryption formats require additional adapters. Structurally damaged files are skipped; Eufyler does not currently salvage individual frames from them.

Exports preserve the camera’s stored timing and resolution changes. Camera clock corrections can cause small differences between the selected wall-clock range and exported duration. Starting between keyframes retains hidden decoder pre-roll through MP4 edit lists; handling can vary between players.

### Event detection

Eufyler looks for separate recording files in folders named `event`, `events`, or `eventrecord`. Clips in the supported format receive event markers on the timeline. Selecting a marker opens playback at that time and sets the clip’s export range.

These markers identify event-folder recordings. Eufyler does not analyse the video to classify motion, people, or objects. Continuous-recording `.txt` sidecars contain seek positions, and `section` files contain recording intervals; neither is an event log.

Unsupported event files are reported separately. Select the entire card to include any event folders stored outside the continuous-recording directory. Event discovery has synthetic fixture coverage; additional event formats need validation with real recordings.

## Command-line options

```sh
./eufyler
./eufyler --dir /path/to/sd-card
./eufyler --no-open
./eufyler --port 8765
```

`--no-open` prints the local address without opening a browser. On macOS, the executable inside the app bundle is `Eufyler.app/Contents/MacOS/eufyler`; a separate `eufyler` launcher is included beside the app.

## Development

Building the application requires Go 1.24 or newer. There are no third-party Go dependencies.

```sh
go test ./...
go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" .
```

To create distribution archives, run `python3 scripts/build.py` with Python 3.11 or newer. Set `EUFYLER_GO` to select a particular Go executable. Building the universal Mac application bundle also requires macOS and its Swift and code-signing tools.

Optional integration tests use `EUFYLER_TEST_CARD` and `EUFYLER_TEST_SERIAL` to read a local card. Browser tests additionally require Node.js, an installed Chrome, `npm install`, and `EUFYLER_URL` set to the running app’s launch URL:

- `npm run test:browser` — card selection, unlocking, playback, range selection, and export.
- `npm run test:polish` — date and event interface fixtures; run after the browser integration test against the same running app.
- `npm run test:motion` — scan transitions, parallax, responsive layout, and reduced-motion behaviour.
- `npm run test:packaging` — release-file exclusions and archive metadata. This can also run directly with `python3 -m unittest discover -s tests -p test_packaging.py`.

Go checks cover parsing, key verification, playback segments, exports across files and gaps, cancellation, and HTTP session isolation. Browser tests run in isolated headless Chrome profiles. Fixtures use synthetic dates and UTC; private recordings and generated test outputs are excluded from release archives.

## Distribution and credits

Use the generated release archives when sharing the app or source. [DISTRIBUTING.md](DISTRIBUTING.md) explains the explicit source manifest, normalized archive metadata, and excluded development files.

Media-key research and required third-party license notices are documented in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
