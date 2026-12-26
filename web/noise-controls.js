import { $, icon } from './ui.js'
import { noiseState, setNoiseEnabled, subscribeNoise } from './noise.js'

const states = {
 off: ['Off', 'Off · Reduce background noise'],
 ready: ['On', 'On · Starts with your microphone'],
 loading: ['Starting…', 'Starting the microphone filter…'],
 active: ['Active', 'Active · Filtering background noise'],
 unavailable: ['Fallback', 'Unavailable · Using standard mic audio']
}

export function noiseControl(place) {
 const settings = place === 'settings'
 return `<button type="button" class="noise-control${settings ? ' choice' : ''}" id="noise-${place}"
  role="switch" aria-label="RNNoise microphone noise suppression" aria-describedby="noise-${place}-status">
  ${icon('audio-lines', settings ? 20 : 17)}
  <span class="noise-copy"><b>RNNoise</b><small id="noise-${place}-status" aria-live="polite"></small></span>
  ${settings ? '<span class="noise-track" aria-hidden="true"></span>' : ''}
 </button>`
}

function paint(place, {enabled, status}) {
 const button = $('#noise-' + place)
 if (!button) return
 const [short, detail] = states[status]
 button.setAttribute('aria-checked', String(enabled))
 button.setAttribute('data-status', status)
 button.title = 'RNNoise · ' + detail
 button.querySelector('small').textContent = place === 'settings' ? detail : short
}

export function wireNoiseControl(place) {
 paint(place, noiseState())
 $('#noise-' + place).onclick = () => setNoiseEnabled(!noiseState().enabled)
}

// Both surfaces rebuild their buttons. Keep one subscription for the page,
// resolving only currently mounted controls when the microphone state changes.
subscribeNoise(state => {
 paint('settings', state)
 paint('call', state)
})
