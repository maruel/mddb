# Pending mddb release notes

## Features

- The embedded voice gateway offers Cohere Transcribe 2 speech recognition: **Cohere Transcribe 2** through Cohere's hosted API when `COHERE_API_KEY` is set, and **Cohere Transcribe Nano 0.45B** on the server's CPU. The **Gemini Live** and **Gemini Live Thinking** choices use `gemini-4-live`.

## Fixes

- Embedded voice conversations with a remote language model no longer fail on every later turn when the user speaks while a tool runs.

## Upgrading

- A customized `voice-choices.toml` must follow Go Mode v0.7.1 or the embedded voice gateway fails to load it. Rename each `remote` to `server`, replace `llamacppsrv = true` with `server = "managed"`, add `server = "managed"` to each locally run engine, and remove `engine = "whistle"` entries. The [Go Mode v0.7.1 release notes](https://github.com/gomodedev/gomode/releases/tag/v0.7.1) list every step. The file gains the new Cohere and `gemini-4-live` choices only when copied from the embedded file.
