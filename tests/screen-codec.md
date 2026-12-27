# Screen encoder compatibility

Run the device-free checks with

    node --test tests/share-video.mjs tests/share-video-calls.mjs tests/share-audio.mjs tests/call-visibility.mjs tests/relay-routes.mjs

Harmony keeps the normal browser offer and answer. The optional optimization
applies only to the outgoing screen transceiver when the original first
codec is VP8. It preserves the existing rate limits, capture, preview,
microphone, stereo audio and retransmission formats. Each peer has its own
selection. A browser can reject or ignore an encoder preference.

## Encrypted call state

Existing peer-to-peer state messages may carry three extra fields. Their
value is a short string made from the exact negotiated H.264 High profile
and level, target frame rate and maximum bitrate in bits per second. For
example, a channel might send **64001f/30/2400000**. Neither browser names
nor device identifiers are included. No field grants access to media.

1. While watching, the viewer sends **screenRx** only if the browser reports
   supported, smooth WebRTC decoding of the profile at 1920 × 1080 and the
   configured rate. Both sides derive the target from local RTP parameters.
2. The sender requires an exact match and an affirmative local report of
   supported, smooth, power-efficient WebRTC encoding. It tries the agreed
   payload with sender parameters, then requests confirmation via **screenTx**.
3. The viewer returns **screenAck** only if its H.264 decoded frame counter
   advances across two observations. It takes at most four readings for
   this initial check. A positive count inherited from VP8 is insufficient.

Older peers ignore these fields. Missing or inconsistent capability reports
keep the existing encoder. The 60 fps path requires level 4.2 or higher.
The 30 fps path also allows level 3.1 with level asymmetry if both endpoints
pass the 1080p checks. Explicit smaller frame or processing limits take
precedence.

## Fallback and measurement

A six-second timeout requests VP8 if the viewer has not confirmed decoding.
Closing the call cancels the checks. Replacing an unconfirmed source cancels
its timeout and restores VP8. There is at most one trial per sender in a call.
The ordinary visible-call statistics also check for repeated resolution loss,
reduced cadence on moving input or an inefficient encoder. Those periodic
checks sleep while the tab is hidden. Timer delivery depends on the browser.

For runtime verification, check actual outbound and inbound codec statistics,
source and decoded frame rates, dimensions, dropped frames, motion latency
and stereo audio. Capability predictions alone cannot establish GPU use,
visual quality, power consumption or delivered frame rate.
