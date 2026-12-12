# Audio transport fixture

`opus-tone.mp4` is an 8,808-byte synthetic tone, generated with libopus through the Go wrapper and the Go MP4 muxer. It contains exactly 2.000 seconds of mono, 24 kHz signed 16-bit PCM: a 440 Hz sine wave with amplitude 7,000. Encoding uses 32 kbps VBR, the voice signal hint, complexity 10 and 20 ms frames.

This fixture contains no human or provider speech and is not evidence of voice quality. Browser checks use it for duration, seeking, blob playback, byte-range streaming and story boundaries. Local boundary cues remain WAV.

Regenerate from the repository root with the installed Opus development library:

```sh
RILL_WRITE_OPUS_FIXTURE="$PWD/frontend/tests/fixtures/opus-tone.mp4" GOMAXPROCS=4 scripts/go.sh test ./internal/audio -run TestGenerateOpusBrowserFixture -v
```
