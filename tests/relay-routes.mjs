// Run with node --test tests/relay-routes.mjs. No devices or network needed.
import test from 'node:test';
import assert from 'node:assert/strict';
import { callRoutes, createCalls, relayNames } from '../web/calls.js';

const primary = { name: 'Primary', iceServers: [{ urls: ['turn:primary.invalid:3478'] }] };
const west = { name: 'West Coast', iceServers: [{ urls: ['turn:west.invalid:3478'] }] };

test('the current directory governs new calls while active routes survive outages', async () => {
  const config = { relayOnly: true, relays: [primary, west] };
  const routes = callRoutes(config, async () => config);
  const active = routes.capture(routes.select(west.name));
  assert.deepEqual(relayNames(config), [primary.name, west.name]);
  assert.deepEqual(await active(), west.iceServers);
  config.relays = [primary];
  assert.deepEqual(relayNames(config), [primary.name]);
  assert.equal(routes.select(west.name), primary.name);
  assert.equal(routes.incoming(west.name), undefined);
  assert.deepEqual(await routes.capture(west.name)(), []);
  assert.deepEqual(await active(), west.iceServers);
  const replacement = routes.capture(routes.select(west.name));
  config.relays = [primary, west];
  assert.equal(routes.select(west.name), west.name);
  assert.deepEqual(await replacement(), primary.iceServers);
});

test('only legacy servers use the older server fields, with no relay-only downgrade', async () => {
  const config = { relayOnly: true, iceServers: primary.iceServers, secondaryIceServers: [{ urls: ['turn:secondary.invalid'] }] };
  assert.deepEqual(relayNames(config), ['Primary', 'Secondary']);
  const routes = callRoutes(config, async () => config);
  assert.deepEqual(await routes.capture('Secondary')(), config.secondaryIceServers);
  config.relays = [];
  assert.deepEqual(relayNames(config), []);
  assert.equal(routes.select('Secondary'), undefined);
  assert.equal(routes.incoming('Direct'), undefined);
  config.relayOnly = false;
  assert.equal(routes.select(), 'Direct');
  assert.deepEqual(await routes.capture('Direct')(), []);
});

test('DM invitations select by name and cannot inject an ICE server', async t => {
  const config = { relayOnly: true, relays: [primary, west] };
  const routes = callRoutes(config, async () => config);
  const seen = [], signals = [];
  const engine = createCalls({
    selfId: 'me', routes, relayOnly: true,
    send: (_, message) => signals.push(message), onChange: state => seen.push(state),
  });
  t.after(() => engine.destroy());
  const payload = { kind: 'invite', id: '1'.repeat(32), src: '2'.repeat(32), iceServers: [{ urls: ['turn:other.invalid'] }] };
  engine.receive('peer', { ...payload, region: 'Unknown' });
  assert.equal(signals.length, 0);
  engine.receive('peer', { ...payload, region: west.name });
  assert.equal(seen.at(-1).region, west.name);
  assert.equal(signals.at(-1).kind, 'ringing');
  assert.deepEqual(await routes.capture(seen.at(-1).region)(), west.iceServers);
});

test('a relay disappearing during screen selection falls back before the invitation', async t => {
  const config = { relayOnly: true, relays: [primary, west] };
  const routes = callRoutes(config, async () => config);
  // Test doubles never invoke a platform media or WebRTC API.
  const track = { readyState: 'live', stop() { this.readyState = 'ended'; } };
  const mediaDevices = {
    async getDisplayMedia() {
      config.relays = [primary];
      return { getTracks: () => [track], getVideoTracks: () => [track], getAudioTracks: () => [] };
    },
    async getUserMedia() { throw Error('No microphone in this test'); },
  };
  for (const [name, value] of Object.entries({
    window: { isSecureContext: true, RTCPeerConnection: class {} }, navigator: { mediaDevices },
  })) {
    const before = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { value, configurable: true });
    t.after(() => before ? Object.defineProperty(globalThis, name, before) : delete globalThis[name]);
  }
  const seen = [], signals = [];
  const engine = createCalls({
    selfId: 'me', routes, relayOnly: true,
    send: (_, message) => signals.push(message), onChange: state => seen.push(state),
  });
  try {
    await engine.start('peer', { screen: true, region: west.name });
    assert.equal(signals[0].region, primary.name);
    assert.equal(seen.at(-1).region, primary.name);
    assert.deepEqual(Object.keys(signals[0]).sort(), ['id', 'kind', 'region', 'src']);
  } finally {
    engine.destroy();
  }
  assert.equal(track.readyState, 'ended');
});
