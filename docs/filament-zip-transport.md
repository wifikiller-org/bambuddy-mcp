# Original filament ZIP attachment diagnosis

The 0.9.0 preview reported `invalid preset ZIP` for
`Filament presets(1).zip`. This error comes from Go's ZIP container reader
after the download returned bytes. That failure happens before reading or
comparing filament parameters. An incomplete response, a different payload,
or an already-invalid local ZIP can produce the same error. The attachment
bytes from the original chat were unavailable for replay, so the cause
remains unverified.

The downloader checks the received byte count against Content-Length when
the origin supplies it. Container rejection reports the received size and
SHA-256. On a fresh read-only preview, compare those values against the
original local file. A difference identifies a different payload at the
parser boundary. A match shifts diagnosis to the original container. An HTTP
or size error is reported earlier at the download stage. The preview leaves
all original parameter values intact.

On macOS, get the local reference values with
`wc -c < 'Filament presets(1).zip'` and
`shasum -a 256 'Filament presets(1).zip'`.
