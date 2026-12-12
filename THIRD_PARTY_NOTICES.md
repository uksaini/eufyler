# Third-party notices

## Media key derivation and recording format

The v1 key derivation and XZYH format handling in `main.go` use John Kelley’s [implementation](https://github.com/John-K/eufy-decrypt) as a reference, available under MIT or Apache-2.0. The MIT option is used here. Its copyright notice and permission are reproduced in `licenses/media-key-MIT.txt`.

Research credits: Christian Guevara and Goeman et al., USENIX WOOT 2024.

The browser UI, local server, MP4 muxer, and packaging are implemented in this project. No external decryptor or FFmpeg executable is included or required at runtime.

## Filesystem reader

The read-only ext4 adapter uses [go-diskfs](https://github.com/diskfs/go-diskfs), under the MIT license (`licenses/diskfs-MIT.txt`). Its compiled dependencies include Google UUID (`licenses/uuid-BSD.txt`) and Go supplementary system packages (`licenses/xsys-BSD.txt`), both under BSD licenses.

## Go

Binary distributions include the Go runtime and standard library. The Go Authors’ BSD license is reproduced in `licenses/Go-LICENSE.txt`.

## Development tools

Playwright and Chrome are used only for development testing. They are not bundled with Eufyler.
