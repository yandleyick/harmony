// Screen sound has its own Opus transceiver. Keep the microphone's speech
// processing, packet duration and bitrate out of this path.
export const shareAudioRate = 192000;

export async function captureShare(fps) {
  // Call the picker before any await. These are preferences, never mandatory
  // constraints. A mono source or a video-only share is still valid.
  const stream = await navigator.mediaDevices.getDisplayMedia({
    video: { width: { ideal: 1920, max: 1920 }, height: { ideal: 1080, max: 1080 },
      frameRate: { ideal: fps, max: fps } },
    audio: { channelCount: { ideal: 2 }, sampleRate: { ideal: 48000 },
      autoGainControl: { ideal: false }, noiseSuppression: { ideal: false } },
    systemAudio: 'include', surfaceSwitching: 'include', selfBrowserSurface: 'exclude',
  });
  const sound = stream.getAudioTracks()[0];
  try {
    if (sound && 'contentHint' in sound) sound.contentHint = 'music';
  } catch { /* Optional hint. Keep the user's selected stream. */ }
  return stream;
}

// RFC 7587: opus/48000/2 alone does not request stereo. Advertise it in
// both directions on the reserved screen-sound slot, even if the share starts
// later. Never edit a remote description, the mic, or an unknown media layout.
export function shareDescription(sdp) {
  const sections = sdp.split(/(?=^m=)/m);
  if (sections.length !== 4 || !sections[1].startsWith('m=audio ') ||
      !sections[2].startsWith('m=video ') || !sections[3].startsWith('m=audio ')) return sdp;
  const eol = sections[3].includes('\r\n') ? '\r\n' : '\n';
  const lines = sections[3].split(eol);
  const media = lines[0].split(/ +/);
  if (media[1] === '0' && !lines.includes('a=bundle-only')) return sdp;
  const map = lines.findIndex(line => /^a=rtpmap:\d+ opus\/48000\/2$/i.test(line));
  if (map < 0) return sdp;
  const pt = lines[map].split(/[ :]/)[1];
  if (!media.slice(3).includes(pt)) return sdp;
  const prefix = 'a=fmtp:' + pt + ' ';
  const index = lines.findIndex(line => line.startsWith(prefix));
  const params = index < 0 ? [] : lines[index].slice(prefix.length).split(';')
    .filter(param => param.trim() && !/^\s*(?:stereo|sprop-stereo|maxaveragebitrate|usedtx)\s*=/i.test(param));
  params.push('stereo=1', 'sprop-stereo=1', 'maxaveragebitrate=' + shareAudioRate, 'usedtx=0');
  const fmtp = prefix + params.join(';');
  if (index < 0) lines.splice(map + 1, 0, fmtp);
  else lines[index] = fmtp;
  sections[3] = lines.join(eol);
  return sections.join('');
}

// Chromium configures its Opus decoder from its local description. A change
// to just the transmitted copy can produce two identical channels. There is
// no standard stereo switch for this codec in setCodecPreferences. Treat the
// local fmtp extension as optional: strict JSEP implementations may reject it.
export async function setShareDescription(pc, generated) {
  const sdp = shareDescription(generated.sdp);
  if (sdp !== generated.sdp) {
    const state = pc.signalingState;
    try {
      return await pc.setLocalDescription({ type: generated.type, sdp });
    } catch (error) {
      if (pc.signalingState !== state || state === 'closed') throw error;
    }
  }
  return pc.setLocalDescription(generated);
}
