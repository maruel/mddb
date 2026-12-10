# Pending mddb release notes

## Features

- Voice settings end the **Voice** section with **Voice gateway**: the gateway's URL and the Go Mode version it runs. The embedded voice gateway serves the new `GET /api/voicegateway/v2/voice/info`.
- During Android voice, phone notifications posted since the conversation began reach the model as silent context. The embedded voice gateway's activity log keeps them for 90 days.

## Fixes

- Embedded voice on a native llama.cpp realtime or OpenAI Realtime choice connects when the client shows reasoning. Setup failed with `unsupported llama.cpp realtime option genai.ReasoningOutput`; the session now connects without reasoning, which these backends do not produce.
